package metadata

import (
	"cmp"
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/bryanwweber/ebook-manager/internal/epub"
)

var errRoundTrip = errors.New("staged EPUB metadata does not match the requested edit")

// StageEPUB rewrites into an empty read/write file, then verifies what a fresh
// import would see. The caller must keep src stable, discard dst on error,
// and handle syncing and publication separately.
func StageEPUB(ctx context.Context, src io.ReaderAt, size int64, dst *os.File, edit epub.Edit) error {
	info, err := epub.Rewrite(ctx, src, size, dst, edit)
	if err != nil {
		return err
	}
	stat, err := dst.Stat()
	if err != nil {
		return err
	}
	before, err := readEPUB(src, size)
	if err != nil {
		return errors.New("cannot read original EPUB metadata")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	after, err := readEPUB(dst, stat.Size())
	if err != nil {
		return errors.New("cannot read staged EPUB metadata")
	}
	if !matchesEdit(before, after, info.Version, edit) {
		return errRoundTrip
	}
	return ctx.Err()
}

// Start from the original file, since the catalog may have normalized its
// names or resolved them to existing groups. Only requested fields may differ.
func matchesEdit(before, after epubMetadata, version string, edit epub.Edit) bool {
	want := before.Metadata
	if edit.Title != "" {
		want.Title = edit.Title
		want.TitleSort = cmp.Or(edit.TitleSort, edit.Title)
	}
	if edit.Authors != nil {
		want.Authors = nil
		for _, a := range edit.Authors {
			want.Authors = append(want.Authors, SortableName{a.Name, cmp.Or(strings.TrimSpace(a.Sort), a.Name)})
		}
	}
	if edit.Series == nil {
		return reflect.DeepEqual(before.positions, after.positions) && reflect.DeepEqual(want, after.Metadata)
	}

	want.Series = nil
	remaining := maps.Clone(before.positions)
	for _, s := range edit.Series {
		position, ok := epub.VolumePosition(version, s.Position)
		if !ok {
			return false
		}
		sort := ""
		if version == "3.0" {
			sort = cmp.Or(strings.TrimSpace(s.Sort), s.Name)
			// A rename frees the old name for a new membership.
			key := cmp.Or(s.Original, s.Name)
			original := remaining[key]
			delete(remaining, key)
			if !s.ExactPosition && original != "" {
				// A draft loaded from the catalog carries the normalized number.
				if n, err := strconv.ParseFloat(original, 64); err == nil && strconv.FormatFloat(n, 'f', -1, 64) == position {
					position = original
				}
			}
			if actual, found := after.positions[s.Name]; !found || actual != position {
				return false
			}
		}
		want.addSeries(s.Name, sort, position)
	}
	// A book can belong to several series. Membership order is independent
	// of author order and can differ between the catalog and the package.
	byName := func(a, b Series) int { return cmp.Compare(a.Name, b.Name) }
	slices.SortFunc(want.Series, byName)
	after.Series = slices.Clone(after.Series)
	slices.SortFunc(after.Series, byName)
	return reflect.DeepEqual(want, after.Metadata)
}

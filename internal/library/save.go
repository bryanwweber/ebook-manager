package library

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"reflect"
	"slices"
	"uuid"

	"github.com/bryanwweber/ebook-manager/internal/epub"
	"github.com/bryanwweber/ebook-manager/internal/metadata"
)

// ErrPublicationPending means the caller must check recovery before retrying.
var ErrPublicationPending = errors.New("EPUB publication needs recovery")

// SaveEPUB publishes a reviewed preview. Only changed fields are embedded:
// import may have matched a different canonical spelling in the catalog.
func (db *DB) SaveEPUB(ctx context.Context, root *os.Root, p EditPreview) error {
	b := p.Before
	current, err := db.Editable(ctx, b.ID)
	if err != nil {
		return err
	}
	if len(p.Changed) == 0 || !reflect.DeepEqual(current, b) {
		return ErrEditConflict
	}
	src, _, digest, err := db.OpenDownload(ctx, root, b.File.ID)
	if err != nil {
		return err
	}
	defer src.Close()
	if digest != b.SHA256 {
		return ErrEditConflict
	}
	info, err := epub.Inspect(src, b.File.Size)
	if err != nil {
		return err
	}
	dir, err := root.OpenRoot(path.Dir(b.File.Path))
	if err != nil {
		return err
	}
	defer dir.Close()
	op := uuid.New()
	stage := stageName(op)
	dst, err := dir.OpenFile(stage, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	discard := true
	defer func() {
		if discard {
			dir.Remove(stage)
		}
	}()
	sum, size, err := stageReplacement(ctx, src, b.File.Size, dst, p.epubEdit())
	if err != nil {
		return err
	}
	if err := syncDirectory(dir); err != nil {
		return err
	}
	// Check the current path after the potentially lengthy rewrite. A stale
	// preview must not commit an operation recovery cannot complete.
	actual, err := fingerprint(dir, path.Base(b.File.Path))
	if err != nil {
		return err
	}
	if actual != (fileVersion{b.SHA256, b.File.Size}) {
		return ErrEditConflict
	}
	// Once committed the staging file belongs to recovery, even if the
	// request is canceled or SQLite returns an ambiguous commit error.
	finish := context.WithoutCancel(ctx)
	err = db.queueEPUBEdit(ctx, p, info.Version, op, sum, size)
	discard = false
	if err != nil {
		var pending bool
		if lookup := db.QueryRowContext(finish, "SELECT EXISTS(SELECT 1 FROM pending_epub_edits WHERE operation_id=?)", op.String()).Scan(&pending); lookup != nil {
			return errors.Join(ErrPublicationPending, err, lookup)
		}
		if !pending {
			discard = true
			return err
		}
	}
	if err := db.finishEPUBEdit(finish, root, op.String()); err != nil {
		return fmt.Errorf("%w: %w", ErrPublicationPending, err)
	}
	return nil
}

// Close the staging handle before the caller syncs its directory.
func stageReplacement(ctx context.Context, src *os.File, size int64, dst *os.File, edit epub.Edit) (sum [sha256.Size]byte, n int64, err error) {
	defer func() { err = errors.Join(err, dst.Close()) }()
	if err = metadata.StageEPUB(ctx, src, size, dst, edit); err != nil {
		return
	}
	if err = dst.Sync(); err != nil {
		return
	}
	h := sha256.New()
	n, err = io.Copy(h, dst)
	copy(sum[:], h.Sum(nil))
	return
}

func (p EditPreview) epubEdit() epub.Edit {
	var edit epub.Edit
	d := p.After
	if slices.Contains(p.Changed, "title") || slices.Contains(p.Changed, "title_sort") {
		edit.Title, edit.TitleSort = d.Title, d.TitleSort
	}
	if slices.Contains(p.Changed, "authors") {
		original := make(map[int64]string)
		for _, a := range p.Before.Draft.Authors {
			original[a.ID] = a.Name
		}
		edit.Authors = make([]epub.Author, len(d.Authors))
		for i, a := range d.Authors {
			edit.Authors[i] = epub.Author{Name: a.Name, Sort: a.Sort, Original: original[a.ID]}
		}
	}
	if slices.Contains(p.Changed, "series") {
		original := make(map[int64]SeriesSelection)
		for _, s := range p.Before.Draft.Series {
			original[s.ID] = s
		}
		edit.Series = make([]epub.Series, len(d.Series))
		for i, s := range d.Series {
			prior, exists := original[s.ID]
			edit.Series[i] = epub.Series{Name: s.Name, Sort: s.Sort, Original: prior.Name, Position: s.Position, ExactPosition: !exists || prior.Position != s.Position}
		}
	}
	return edit
}

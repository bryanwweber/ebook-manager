package library

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strings"
	"uuid"

	"github.com/bryanwweber/ebook-manager/internal/epub"
	"github.com/bryanwweber/ebook-manager/internal/metadata"
)

// ErrPublicationPending means the caller must check recovery before retrying.
var ErrPublicationPending = errors.New("EPUB publication needs recovery")

func (p EditPreview) checkRevision(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) error {
	b := p.Before
	var current bool
	err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM books b JOIN files f ON f.book_id=b.id
        WHERE b.id=? AND b.metadata_revision=? AND f.id=? AND f.format='EPUB'
        AND f.relative_path=? AND f.sha256=? AND f.size_bytes=?
        AND NOT EXISTS(SELECT 1 FROM pending_epub_edits WHERE file_id=f.id))`,
		b.ID, b.Draft.Revision, b.File.ID, b.File.Path, b.SHA256, b.File.Size).Scan(&current)
	if err != nil {
		return err
	}
	if !current || len(p.Changed) == 0 {
		return ErrEditConflict
	}
	return nil
}

// SaveEPUB consumes the archive inspected for this review. The caller keeps
// its matching download open through the save. Only changed fields are embedded:
// import may have matched a different canonical spelling in the catalog.
func (db *DB) SaveEPUB(ctx context.Context, root *os.Root, p EditPreview, source *epub.Archive) (result error) {
	if err := db.beginWrite(ctx); err != nil {
		return err
	}
	defer db.endWrite()
	b := p.Before
	if err := p.checkRevision(ctx, db); err != nil {
		return err
	}
	dir, err := root.OpenRoot(path.Dir(b.File.Path))
	if err != nil {
		return err
	}
	defer dir.Close()
	actual, err := fingerprint(dir, path.Base(b.File.Path))
	if err != nil {
		return err
	}
	if actual != (fileVersion{b.SHA256, b.File.Size}) {
		return ErrEditConflict
	}
	version := source.Info().Version
	var fields metadata.Metadata
	if slices.Contains(p.Changed, "authors") || slices.Contains(p.Changed, "series") {
		fields = metadata.EPUBFields(source.Fields())
	}
	edit, err := p.epubEdit(fields, version)
	if err != nil {
		return err
	}
	op := uuid.New()
	// An EPUB 2 series sort only exists in the catalog. Leave the file
	// untouched, including its ZIP timestamps, for a sort-only change.
	catalogOnly := version == "2.0" && p.catalogSeriesOnly()
	var sum [sha256.Size]byte
	size := b.File.Size
	discard := false
	if catalogOnly {
		if _, err := hex.Decode(sum[:], []byte(actual.digest)); err != nil {
			return err
		}
	} else {
		dst, err := db.createStage(ctx, dir, op, b.File)
		if err != nil {
			return err
		}
		discard = true
		defer func() {
			if discard {
				result = errors.Join(result, db.discardStage(context.WithoutCancel(ctx), dir, op))
			}
		}()
		sum, size, err = stageReplacement(ctx, source, dst, edit)
		if err != nil {
			return err
		}
		if err := syncDirectory(dir); err != nil {
			return err
		}
	}
	// Once committed the staging file belongs to recovery, even if the
	// request is canceled or SQLite returns an ambiguous commit error.
	finish := context.WithoutCancel(ctx)
	err = db.queueEPUBEdit(ctx, p, op, sum, size)
	if hex.EncodeToString(sum[:]) == b.SHA256 {
		// Identical bytes require no rename, even on an uncertain commit.
		return err
	}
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
	// The writer has protected both verified files since staging. Only
	// startup recovery needs to rediscover and hash them from the journal.
	if err = dir.Rename(stageName(op), path.Base(b.File.Path)); err == nil {
		err = syncDirectory(dir)
	}
	if err == nil {
		err = db.clearPending(finish, op.String())
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrPublicationPending, err)
	}
	return nil
}

func (p EditPreview) catalogSeriesOnly() bool {
	a, b := p.Before.Draft.Series, p.After.Series
	return slices.Equal(p.Changed, []string{"series"}) && len(a) == 1 && len(b) == 1 &&
		a[0].Name == b[0].Name && a[0].Position == b[0].Position
}

// Close the staging handle before the caller syncs its directory.
func stageReplacement(ctx context.Context, src *epub.Archive, dst *os.File, edit epub.Edit) (sum [sha256.Size]byte, n int64, err error) {
	defer func() { err = errors.Join(err, dst.Close()) }()
	if _, err = src.Rewrite(ctx, dst, edit); err != nil {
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

// Never replace a list that import collapsed into fewer catalog entries.
// Authors have a credit order. Series must instead match by canonical name.
var errIncompleteList = errors.New("cannot match all EPUB entries to catalog groups")

func (p *EditPreview) epubEdit(source metadata.Metadata, version string) (epub.Edit, error) {
	var edit epub.Edit
	before, d := p.Before.Draft, p.After
	if slices.Contains(p.Changed, "title") || slices.Contains(p.Changed, "title_sort") {
		edit.Title, edit.TitleSort = d.Title, d.TitleSort
	}
	if slices.Contains(p.Changed, "authors") {
		if len(before.Authors) != len(source.Authors) {
			return edit, errIncompleteList
		}
		original := make(map[int64]string)
		for i, a := range before.Authors {
			if nameKey(a.Name) != nameKey(source.Authors[i].Name) {
				return edit, errIncompleteList
			}
			original[a.ID] = source.Authors[i].Name
		}
		edit.Authors = make([]epub.Author, len(d.Authors))
		for i, a := range d.Authors {
			// A different catalog identity must never inherit the old
			// person's EPUB refinements, even if the names coincide.
			name, linked := original[a.ID]
			edit.Authors[i] = epub.Author{Name: a.Name, Sort: a.Sort, Original: name, New: !linked}
		}
	}
	if !slices.Contains(p.Changed, "series") {
		return edit, nil
	}
	if len(before.Series) != len(source.Series) {
		return edit, errIncompleteList
	}
	byName := make(map[string]metadata.Series)
	for _, s := range source.Series {
		byName[nameKey(s.Name)] = s
	}
	type membership struct {
		source   metadata.Series
		position string
	}
	original := make(map[int64]membership)
	for _, s := range before.Series {
		key := nameKey(s.Name)
		raw, ok := byName[key]
		if !ok {
			return edit, errIncompleteList
		}
		delete(byName, key)
		original[s.ID] = membership{raw, s.Position}
	}
	// Preserve the reviewed snapshot. Resolve only unchanged numeric
	// fallbacks from the original package before recording the edit.
	p.After.Series = slices.Clone(d.Series)
	edit.Series = make([]epub.Series, len(d.Series))
	for i, s := range d.Series {
		prior, exists := original[s.ID]
		exact := !exists || prior.position != s.Position
		raw := prior.source.PositionText
		if !exact && version == "3.0" && strings.Contains(raw, ".") {
			if number, ok := epub.VolumePosition("2.0", raw); ok && number == s.Position {
				s.Position = raw
				p.After.Series[i].Position = raw
			}
		}
		edit.Series[i] = epub.Series{Name: s.Name, Sort: s.Sort, Original: prior.source.Name, Position: s.Position, ExactPosition: exact}
	}
	return edit, nil
}

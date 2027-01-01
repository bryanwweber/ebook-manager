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
	"strconv"
	"strings"
	"time"
	"uuid"

	"github.com/bryanwweber/ebook-manager/internal/epub"
	"github.com/bryanwweber/ebook-manager/internal/metadata"
)

// ErrAfterRename means the operator must verify the EPUB and catalog together.
var ErrAfterRename = errors.New("EPUB replaced but catalog consistency is uncertain")

func (p EditPreview) checkRevision(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) error {
	b := p.Before
	var current bool
	err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM books b JOIN files f ON f.book_id=b.id
        WHERE b.id=? AND b.metadata_revision=? AND f.id=? AND f.format='EPUB'
        AND f.relative_path=? AND f.sha256=? AND f.size_bytes=?)`,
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
	var temp string
	var size int64
	var sum [sha256.Size]byte
	if !p.CatalogOnly(version) {
		temp = ".epub-edit-" + uuid.New().String() + ".tmp"
		dst, err := dir.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if err != nil {
			return err
		}
		defer func() {
			if temp != "" {
				result = errors.Join(result, dir.Remove(temp))
			}
		}()
		sum, size, err = stageReplacement(ctx, source, dst, edit)
		if err != nil {
			return err
		}
	}
	// Do not let a disconnect roll back the catalog after rename.
	finish := context.WithoutCancel(ctx)
	tx, err := db.BeginTx(finish, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := p.revalidate(ctx, tx); err != nil {
		return err
	}
	db.publication.Lock()
	defer db.publication.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if temp != "" {
		if err := dir.Rename(temp, path.Base(b.File.Path)); err != nil {
			return err
		}
		temp = ""
		defer func() {
			if result != nil {
				result = fmt.Errorf("%w: %w", ErrAfterRename, result)
			}
		}()
		if err := syncDirectory(dir); err != nil {
			return err
		}
		if _, err := tx.ExecContext(finish, "UPDATE files SET sha256=?,size_bytes=? WHERE id=?", hex.EncodeToString(sum[:]), size, b.File.ID); err != nil {
			return err
		}
	}
	return p.commit(finish, tx)
}

func (p EditPreview) revalidate(ctx context.Context, tx *sql.Tx) error {
	if err := p.checkRevision(ctx, tx); err != nil {
		return err
	}
	for _, g := range p.groups {
		state, err := g.queries.lookup(ctx, tx, g.id)
		if err != nil {
			return err
		}
		if state != g.state {
			return ErrEditConflict
		}
		if g.key != "" {
			var duplicate bool
			if err := tx.QueryRowContext(ctx, g.queries.duplicate, g.key, g.id).Scan(&duplicate); err != nil {
				return err
			}
			if duplicate != g.duplicate {
				return ErrEditConflict
			}
		}
	}

	return nil
}

func (p EditPreview) commit(ctx context.Context, tx *sql.Tx) error {
	b := p.Before
	now := time.Now().UTC().Format("2006-01-02T15:04:05.000000Z")
	d := p.After
	if err := p.saveIDs(ctx, tx); err != nil {
		return err
	}
	if slices.Contains(p.Changed, "authors") {
		if err := replaceAuthors(ctx, tx, b.ID, d.Authors); err != nil {
			return err
		}
	}
	if slices.Contains(p.Changed, "series") {
		if err := replaceSeries(ctx, tx, b.ID, d.Series); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE books SET title=?,title_sort=?,last_modified=?,
		metadata_revision=metadata_revision+1 WHERE id=?`, d.Title, d.TitleSort, now, b.ID); err != nil {
		return err
	}
	return tx.Commit()
}

// CatalogOnly reports whether Save will leave the original file untouched.
func (p EditPreview) CatalogOnly(version string) bool {
	for _, field := range p.Changed {
		if field == "hardcover_book" || field == "hardcover_edition" || field == "series" && p.seriesSortOnly(version) {
			continue
		}
		return false
	}
	return len(p.Changed) > 0
}

// Leave the original Calibre fields untouched even when another edit
// (for example a title correction) needs an archive rewrite.
func (p EditPreview) seriesSortOnly(version string) bool {
	a, b := p.Before.Draft.Series, p.After.Series
	return version == "2.0" && len(a) == 1 && len(b) == 1 &&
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
	edit := epub.Edit{ISBNs: p.ChangedISBNs()}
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
	if !slices.Contains(p.Changed, "series") || p.seriesSortOnly(version) {
		return edit, nil
	}
	return p.seriesEdit(edit, source.Series, version)
}

// ReviewSeries resolves legacy numeric positions against the same source as Save.
// The review digest already binds the catalog draft and source SHA-256.
func (p EditPreview) ReviewSeries(source *epub.Archive) ([]SeriesSelection, error) {
	if slices.Contains(p.Changed, "series") && !p.seriesSortOnly(source.Info().Version) {
		_, err := p.seriesEdit(epub.Edit{}, metadata.EPUBFields(source.Fields()).Series, source.Info().Version)
		if err != nil {
			return nil, err
		}
	}
	return p.After.Series, nil
}

func (p *EditPreview) seriesEdit(edit epub.Edit, series []metadata.Series, version string) (epub.Edit, error) {
	before, d := p.Before.Draft, p.After
	if len(before.Series) != len(series) {
		return edit, errIncompleteList
	}
	// Exact display names distinguish intentionally separate identities
	// with the same folded key. Only use a unique folded fallback on import.
	byName := make(map[string]metadata.Series)
	for _, s := range series {
		byName[s.Name] = s
	}
	type membership struct {
		source   metadata.Series
		position string
	}
	original := make(map[int64]membership)
	for _, s := range before.Series {
		if raw, ok := byName[s.Name]; ok {
			original[s.ID] = membership{raw, s.Position}
			delete(byName, s.Name)
		}
	}
	for _, s := range before.Series {
		if _, ok := original[s.ID]; ok {
			continue
		}
		key := nameKey(s.Name)
		for name, raw := range byName {
			if nameKey(name) != key {
				continue
			}
			if _, matched := original[s.ID]; matched {
				return edit, errIncompleteList
			}
			original[s.ID] = membership{raw, s.Position}
			delete(byName, name)
		}
		if _, matched := original[s.ID]; !matched {
			return edit, errIncompleteList
		}
	}
	// Preserve the reviewed snapshot. Resolve only unchanged numeric
	// fallbacks from the original package before recording the edit.
	p.After.Series = slices.Clone(d.Series)
	edit.Series = make([]epub.Series, len(d.Series))
	for i, s := range d.Series {
		prior, exists := original[s.ID]
		exact := !exists || prior.position != s.Position
		// Splitting a shared series to correct its sort changes the ID.
		// Recover only the volume spelling, never the old XML identity.
		volume := prior
		if !exists {
			for _, old := range before.Series {
				if old.Name == s.Name && !slices.ContainsFunc(d.Series, func(next SeriesSelection) bool { return next.ID == old.ID }) {
					volume = original[old.ID]
					break
				}
			}
		}
		raw := volume.source.PositionText
		if volume.position == s.Position && version == "3.0" && strings.Contains(raw, ".") {
			if number, ok := epub.VolumePosition("2.0", raw); ok && number == s.Position {
				s.Position = raw
				p.After.Series[i].Position = raw
			}
		}
		edit.Series[i] = epub.Series{Name: s.Name, Sort: s.Sort, Original: prior.source.Name, New: !exists, Position: s.Position, ExactPosition: exact}
	}
	return edit, nil
}

// Save the exact identity chosen during preview. An explicit new group must
// remain distinct even if an existing group has the same normalized name.
func (q groupQueries) saveSelection(ctx context.Context, tx *sql.Tx, g Selection) (int64, error) {
	if g.ID == 0 {
		res, err := tx.ExecContext(ctx, q.insert, g.Name, g.Sort, nameKey(g.Name))
		if err != nil {
			return 0, err
		}
		return res.LastInsertId()
	}
	if g.Rename {
		if _, err := tx.ExecContext(ctx, q.rename, g.Name, g.Sort, nameKey(g.Name), g.ID); err != nil {
			return 0, err
		}
	}
	return g.ID, nil
}

func replaceAuthors(ctx context.Context, tx *sql.Tx, book string, authors []Selection) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM book_authors WHERE book_id=?", book); err != nil {
		return err
	}
	for i, a := range authors {
		id, err := authorQueries.saveSelection(ctx, tx, a)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO book_authors(book_id,author_id,position) VALUES(?,?,?)", book, id, i); err != nil {
			return err
		}
	}
	return nil
}

func replaceSeries(ctx context.Context, tx *sql.Tx, book string, series []SeriesSelection) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM book_series WHERE book_id=?", book); err != nil {
		return err
	}
	for _, s := range series {
		id, err := seriesQueries.saveSelection(ctx, tx, s.Selection)
		if err != nil {
			return err
		}
		var pos sql.NullFloat64
		if s.Position != "" {
			pos.Float64, err = strconv.ParseFloat(s.Position, 64)
			if err != nil {
				return err
			}
			pos.Valid = true
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO book_series(book_id,series_id,position,position_text)
			VALUES(?,?,?,NULLIF(?,''))`, book, id, pos, s.Position); err != nil {
			return err
		}
	}
	return nil
}

type fileVersion struct {
	digest string
	size   int64
}

func syncDirectory(dir *os.Root) error {
	parent, err := dir.Open(".")
	if err != nil {
		return err
	}
	defer parent.Close()
	return parent.Sync()
}

func fingerprint(dir *os.Root, name string) (fileVersion, error) {
	info, err := dir.Lstat(name)
	if err != nil {
		return fileVersion{}, err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > epub.MaxSize {
		return fileVersion{}, errors.New("invalid EPUB file or size")
	}
	f, err := dir.Open(name)
	if err != nil {
		return fileVersion{}, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return fileVersion{}, errors.New("EPUB changed during open")
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, info.Size()+1))
	if err != nil {
		return fileVersion{}, err
	}
	if n != info.Size() {
		return fileVersion{}, errors.New("EPUB changed while reading")
	}
	return fileVersion{hex.EncodeToString(h.Sum(nil)), n}, nil
}

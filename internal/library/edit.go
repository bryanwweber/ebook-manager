package library

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/bryanwweber/ebook-manager/internal/metadata"
)

// ID zero explicitly creates a new identity. Existing IDs carry the spelling
// seen by the editor so a concurrent change cannot silently retarget a draft.
type Selection struct {
	ID int64
	metadata.SortableName
	Rename bool
}

type SeriesSelection struct {
	Selection
	// Retain submitted text until validation, including the distinction
	// between an omitted number and volume zero.
	Position string
}

type EditDraft struct {
	Revision         int64
	Title, TitleSort string
	Authors          []Selection
	Series           []SeriesSelection
}

type EditableBook struct {
	ID                     string
	File                   File
	SHA256                 string
	Identifiers            []metadata.Identifier
	AuthorUses, SeriesUses map[int64]int
	Draft                  EditDraft
}

// Editable returns a consistent snapshot, preserving case and author order.
// PDF-only and missing books both return sql.ErrNoRows.
func (db *DB) Editable(ctx context.Context, id string) (EditableBook, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return EditableBook{}, err
	}
	defer tx.Rollback()
	return readEditable(ctx, tx, id)
}

func readEditable(ctx context.Context, tx *sql.Tx, id string) (EditableBook, error) {
	b := EditableBook{ID: id, AuthorUses: make(map[int64]int), SeriesUses: make(map[int64]int)}
	d := &b.Draft
	err := tx.QueryRowContext(ctx, `SELECT b.metadata_revision,b.title,b.title_sort,
		f.id,f.format,f.relative_path,f.size_bytes,f.sha256
		FROM books b JOIN files f ON b.id=f.book_id WHERE b.id=? AND f.format='EPUB'`, id).
		Scan(&d.Revision, &d.Title, &d.TitleSort, &b.File.ID, &b.File.Format, &b.File.Path, &b.File.Size, &b.SHA256)
	if err != nil {
		return EditableBook{}, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT a.id,a.name,a.sort_name,
		(SELECT count(*) FROM book_authors WHERE author_id=a.id)
		FROM book_authors ba JOIN authors a ON a.id=ba.author_id
		WHERE ba.book_id=? ORDER BY ba.position`, id)
	if err != nil {
		return EditableBook{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var a Selection
		var uses int
		if err := rows.Scan(&a.ID, &a.Name, &a.Sort, &uses); err != nil {
			return EditableBook{}, err
		}
		d.Authors = append(d.Authors, a)
		b.AuthorUses[a.ID] = uses
	}
	if err := rows.Err(); err != nil {
		return EditableBook{}, err
	}

	rows, err = tx.QueryContext(ctx, `SELECT s.id,s.name,s.sort_name,bs.position,
		(SELECT count(*) FROM book_series WHERE series_id=s.id)
		FROM book_series bs JOIN series s ON s.id=bs.series_id
		WHERE bs.book_id=? ORDER BY s.id`, id)
	if err != nil {
		return EditableBook{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var s SeriesSelection
		var uses int
		var position sql.NullFloat64
		if err := rows.Scan(&s.ID, &s.Name, &s.Sort, &position, &uses); err != nil {
			return EditableBook{}, err
		}
		if position.Valid {
			s.Position = strconv.FormatFloat(position.Float64, 'f', -1, 64)
		}
		d.Series = append(d.Series, s)
		b.SeriesUses[s.ID] = uses
	}
	if err := rows.Err(); err != nil {
		return EditableBook{}, err
	}

	rows, err = tx.QueryContext(ctx, "SELECT type,value FROM identifiers WHERE book_id=? ORDER BY type,value", id)
	if err != nil {
		return EditableBook{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var identifier metadata.Identifier
		if err := rows.Scan(&identifier.Type, &identifier.Value); err != nil {
			return EditableBook{}, err
		}
		b.Identifiers = append(b.Identifiers, identifier)
	}
	return b, rows.Err()
}

var ErrEditConflict = errors.New("book or group changed; reload before saving")

type FieldError struct {
	Field, Message string
}

func (e *FieldError) Error() string { return e.Field + ": " + e.Message }

// EditPreview is read-only. Publication must repeat the same checks in its
// write transaction before modifying any groups or advancing the revision.
type EditPreview struct {
	Before   EditableBook
	After    EditDraft
	Changed  []string
	Warnings []string
}

func (db *DB) PreviewEdit(ctx context.Context, id string, d EditDraft, version string) (EditPreview, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return EditPreview{}, err
	}
	defer tx.Rollback()
	return previewEdit(ctx, tx, id, d, version)
}

func previewEdit(ctx context.Context, tx *sql.Tx, id string, d EditDraft, version string) (EditPreview, error) {
	b, err := readEditable(ctx, tx, id)
	if err != nil {
		return EditPreview{}, err
	}
	if d.Revision != b.Draft.Revision {
		return EditPreview{}, ErrEditConflict
	}
	if version != "2.0" && version != "3.0" {
		return EditPreview{}, &FieldError{"version", "unsupported EPUB version"}
	}
	if version == "2.0" && len(d.Series) > 1 {
		return EditPreview{}, &FieldError{"series", "EPUB 2 supports one series in this editor"}
	}
	if err := checkName("title", &d.Title, &d.TitleSort, metadata.SortableName{Name: b.Draft.Title, Sort: b.Draft.TitleSort}); err != nil {
		return EditPreview{}, err
	}

	d.Authors = slices.Clone(d.Authors)
	d.Series = slices.Clone(d.Series)
	p := EditPreview{Before: b}
	seen := make(map[int64]bool)
	for i := range d.Authors {
		if err := p.checkGroup(ctx, tx, "authors", i, &d.Authors[i], b.AuthorUses, seen); err != nil {
			return EditPreview{}, err
		}
	}
	clear(seen)
	for i := range d.Series {
		s := &d.Series[i]
		if err := p.checkGroup(ctx, tx, "series", i, &s.Selection, b.SeriesUses, seen); err != nil {
			return EditPreview{}, err
		}
		pos, ok := decimalPosition(s.Position)
		if ok {
			s.Position = pos
		} else {
			// Leave an imported negative position untouched on unrelated edits.
			magnitude, negative := strings.CutPrefix(s.Position, "-")
			if _, valid := decimalPosition(magnitude); !negative || !valid || !slices.Contains(b.Draft.Series, *s) {
				return EditPreview{}, &FieldError{fmt.Sprintf("series[%d].position", i), "enter a nonnegative decimal without loss of precision"}
			}
		}
		if version == "2.0" && s.Name != s.Sort {
			p.Warnings = append(p.Warnings, "EPUB 2 series sort is stored only in the catalog")
		}
	}
	p.After = d
	if b.Draft.Title != d.Title {
		p.Changed = append(p.Changed, "title")
	}
	if b.Draft.TitleSort != d.TitleSort {
		p.Changed = append(p.Changed, "title_sort")
	}
	if !slices.Equal(b.Draft.Authors, d.Authors) {
		p.Changed = append(p.Changed, "authors")
	}
	if !slices.Equal(b.Draft.Series, d.Series) {
		p.Changed = append(p.Changed, "series")
	}
	return p, nil
}

func (p *EditPreview) checkGroup(ctx context.Context, tx *sql.Tx, kind string, index int, g *Selection, uses map[int64]int, seen map[int64]bool) error {
	field := fmt.Sprintf("%s[%d]", kind, index)
	if g.ID < 0 || (g.ID == 0 && g.Rename) {
		return &FieldError{field, "invalid group reference"}
	}
	if g.ID != 0 && seen[g.ID] {
		return &FieldError{field, "group already selected"}
	}
	seen[g.ID] = true
	var stored metadata.SortableName
	// kind comes only from the two literal calls in previewEdit.
	if g.ID != 0 {
		err := tx.QueryRowContext(ctx, "SELECT name,sort_name FROM "+kind+" WHERE id=?", g.ID).Scan(&stored.Name, &stored.Sort)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrEditConflict
		}
		if err != nil {
			return err
		}
	}
	if err := checkName(field, &g.Name, &g.Sort, stored); err != nil {
		return err
	}
	if g.ID != 0 {
		if stored == g.SortableName {
			g.Rename = false
			return nil
		}
		if !g.Rename || uses[g.ID] != 1 {
			return ErrEditConflict
		}
	} else {
		p.Warnings = append(p.Warnings, field+": create new group")
	}
	var exists bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM "+kind+" WHERE name_key=? AND id<>?)", nameKey(g.Name), g.ID).Scan(&exists); err != nil {
		return err
	}
	if exists {
		p.Warnings = append(p.Warnings, field+": matching name already exists")
	}
	return nil
}

func checkName(field string, name, sort *string, stored metadata.SortableName) error {
	if !validXML(*name) || !validXML(*sort) {
		return &FieldError{field, "invalid XML text"}
	}
	if strings.TrimSpace(*name) == "" {
		return &FieldError{field, "a name is required"}
	}
	// Legacy imports can contain significant whitespace. Clean only fields
	// the operator supplied or changed, preserving the other spelling exactly.
	if *name != stored.Name {
		*name = strings.TrimSpace(*name)
	}
	if *sort != stored.Sort || stored.Name == "" {
		*sort = strings.TrimSpace(*sort)
		if *sort == "" {
			*sort = *name
		}
	}
	return nil
}

func validXML(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if (r < 0x20 && r != '\t' && r != '\n' && r != '\r') || r == 0xfffe || r == 0xffff {
			return false
		}
	}
	return true
}

// SQLite stores positions as REAL. Reject input that changes when rendered
// back as a decimal, rather than silently rounding a volume number.
func decimalPosition(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", true
	}
	whole, fraction, dot := strings.Cut(s, ".")
	if whole == "" || (dot && fraction == "") {
		return "", false
	}
	for _, r := range whole + fraction {
		if r < '0' || r > '9' {
			return "", false
		}
	}
	whole = strings.TrimLeft(whole, "0")
	if whole == "" {
		whole = "0"
	}
	s = whole
	if f := strings.TrimRight(fraction, "0"); f != "" {
		s += "." + f
	}
	v, err := strconv.ParseFloat(s, 64)
	return s, err == nil && strconv.FormatFloat(v, 'f', -1, 64) == s
}

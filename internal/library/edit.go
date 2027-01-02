package library

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/bryanwweber/ebook-manager/internal/epub"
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
	IDs              BookIDs
	Revision         int64
	Title, TitleSort string
	Authors          []Selection
	Series           []SeriesSelection
}

type EditableBook struct {
	HasCover               bool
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
	err := tx.QueryRowContext(ctx, `SELECT b.metadata_revision,b.title,b.title_sort,b.cover_path IS NOT NULL,
		f.id,f.format,f.relative_path,f.size_bytes,f.sha256
		FROM books b JOIN files f ON b.id=f.book_id WHERE b.id=? AND f.format='EPUB'`, id).
		Scan(&d.Revision, &d.Title, &d.TitleSort, &b.HasCover, &b.File.ID, &b.File.Format, &b.File.Path, &b.File.Size, &b.SHA256)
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

	rows, err = tx.QueryContext(ctx, `SELECT s.id,s.name,s.sort_name,bs.position,coalesce(bs.position_text,''),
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
		if err := rows.Scan(&s.ID, &s.Name, &s.Sort, &position, &s.Position, &uses); err != nil {
			return EditableBook{}, err
		}
		if position.Valid && s.Position == "" {
			s.Position = strconv.FormatFloat(position.Float64, 'f', -1, 64)
		}
		d.Series = append(d.Series, s)
		b.SeriesUses[s.ID] = uses
	}
	if err := rows.Err(); err != nil {
		return EditableBook{}, err
	}

	var isbns []string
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
		if identifier.Type == "isbn" {
			// Imported numbers can wrap across lines. The editor uses one line per ISBN.
			isbns = append(isbns, strings.Join(strings.Fields(identifier.Value), " "))
		} else if v := d.IDs.field(identifier.Type); v != nil {
			*v = identifier.Value
		}
	}
	d.IDs.ISBN = strings.Join(isbns, "\n")
	return b, rows.Err()
}

var ErrEditConflict = errors.New("book or group changed; reload before saving")

type FieldError struct {
	Field, Message string
}

func (e *FieldError) Error() string { return e.Field + ": " + e.Message }

// EditPreview is read-only. Keep the group state needed to detect changes
// while waiting for the writer, including groups selected from another book.
type EditPreview struct {
	Before      EditableBook
	After       EditDraft
	Changed     []string
	EPUBChanges []FieldChange
	fileEdit    *epub.Edit
	Warnings    []string
	groups      []reviewedGroup
}

func (db *DB) PreviewEdit(ctx context.Context, id string, d EditDraft, version string) (EditPreview, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return EditPreview{}, err
	}
	defer tx.Rollback()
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
		if err := p.checkGroup(ctx, tx, &authorQueries, i, &d.Authors[i], b.AuthorUses, seen); err != nil {
			return EditPreview{}, err
		}
	}
	clear(seen)
	for i := range d.Series {
		s := &d.Series[i]
		if err := p.checkGroup(ctx, tx, &seriesQueries, i, &s.Selection, b.SeriesUses, seen); err != nil {
			return EditPreview{}, err
		}
		pos, ok := epub.VolumePosition(version, s.Position)
		if ok {
			// An imported EPUB 2 index may still have trailing zeros.
			// Editing a different field must not trigger a series rewrite.
			if version != "2.0" || !slices.ContainsFunc(b.Draft.Series, func(old SeriesSelection) bool {
				return old.Position == s.Position && old.Name == s.Name
			}) {
				s.Position = pos
			}
		} else {
			// Leave an imported negative position untouched on unrelated edits.
			magnitude, negative := strings.CutPrefix(s.Position, "-")
			if _, valid := epub.VolumePosition(version, magnitude); !negative || !valid || !slices.Contains(b.Draft.Series, *s) {
				return EditPreview{}, &FieldError{fmt.Sprintf("series[%d].position", i), "enter a nonnegative decimal without loss of precision"}
			}
		}
		if version == "2.0" && s.Name != s.Sort {
			p.Warnings = append(p.Warnings, "EPUB 2 series sort is stored only in the catalog")
		}
	}
	if err := p.checkIDs(&d.IDs); err != nil {
		return EditPreview{}, err
	}
	p.After = d
	if b.Draft.Title != d.Title {
		p.Changed = append(p.Changed, "title")
	}
	if b.Draft.TitleSort != d.TitleSort {
		p.Changed = append(p.Changed, "title_sort")
	}
	if !slices.Equal(b.Draft.Authors, d.Authors) {
		// The EPUB writer cannot distinguish two identical display credits.
		names := make(map[string]bool)
		keys := make(map[string]Selection)
		for i, a := range d.Authors {
			if names[a.Name] {
				return EditPreview{}, &FieldError{fmt.Sprintf("authors[%d]", i), "duplicate display name"}
			}
			names[a.Name] = true
			key := nameKey(a.Name)
			if other, ok := keys[key]; ok && (a.ID == 0 || a.Rename || other.ID == 0 || other.Rename) {
				p.Warnings = append(p.Warnings, fmt.Sprintf("Authors %q and %q match in this draft. Check that they are different people.", other.Name, a.Name))
			}
			keys[key] = a
		}
		p.Changed = append(p.Changed, "authors")
	}
	if !slices.Equal(b.Draft.Series, d.Series) {
		names := make(map[string]bool)
		keys := make(map[string]string)
		for i, s := range d.Series {
			if names[s.Name] {
				return EditPreview{}, &FieldError{fmt.Sprintf("series[%d]", i), "duplicate display name"}
			}
			names[s.Name] = true
			key := nameKey(s.Name)
			if other, ok := keys[key]; ok {
				p.Warnings = append(p.Warnings, fmt.Sprintf("Series %q and %q match in this draft. Check that they are different series.", other, s.Name))
			}
			keys[key] = s.Name
		}
		p.Changed = append(p.Changed, "series")
	}
	return p, nil
}

type groupState struct {
	name metadata.SortableName
	uses int
}

type reviewedGroup struct {
	queries   *groupQueries
	id        int64
	state     groupState
	key       string // Only new or renamed groups can trigger a duplicate warning.
	duplicate bool
}

func (q *groupQueries) lookup(ctx context.Context, tx *sql.Tx, id int64) (groupState, error) {
	var state groupState
	if id == 0 {
		return state, nil
	}
	err := tx.QueryRowContext(ctx, q.byID, id).Scan(&state.name.Name, &state.name.Sort, &state.uses)
	if errors.Is(err, sql.ErrNoRows) {
		return state, ErrEditConflict
	}
	return state, err
}

func (p *EditPreview) checkGroup(ctx context.Context, tx *sql.Tx, q *groupQueries, index int, g *Selection, uses map[int64]int, seen map[int64]bool) error {
	field := fmt.Sprintf("%s[%d]", q.kind, index)
	if g.ID < 0 || (g.ID == 0 && g.Rename) {
		return &FieldError{field, "invalid group reference"}
	}
	if g.ID != 0 && seen[g.ID] {
		return &FieldError{field, "group already selected"}
	}
	seen[g.ID] = true
	state, err := q.lookup(ctx, tx, g.ID)
	if err != nil {
		return err
	}
	if err := checkName(field, &g.Name, &g.Sort, state.name); err != nil {
		return err
	}
	group := reviewedGroup{queries: q, id: g.ID, state: state}
	if g.ID != 0 {
		if state.name == g.SortableName {
			p.groups = append(p.groups, group)
			g.Rename = false
			return nil
		}
		if !g.Rename || uses[g.ID] != 1 {
			return ErrEditConflict
		}
	} else {
		p.Warnings = append(p.Warnings, fmt.Sprintf("Create a new group for %q.", g.Name))
	}
	group.key = nameKey(g.Name)
	if err := tx.QueryRowContext(ctx, q.duplicate, group.key, g.ID).Scan(&group.duplicate); err != nil {
		return err
	}
	p.groups = append(p.groups, group)
	if group.duplicate {
		p.Warnings = append(p.Warnings, fmt.Sprintf("A matching name already exists for %q. Check whether to reuse it.", g.Name))
	}
	return nil
}

func checkName(field string, name, sort *string, stored metadata.SortableName) error {
	if !epub.ValidText(*name) || !epub.ValidText(*sort) {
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

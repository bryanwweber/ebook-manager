package library

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/bryanwweber/ebook-manager/internal/metadata"
)

func editCatalog(t *testing.T) (*DB, string) {
	t.Helper()
	dir := t.TempDir()
	db, err := Open(filepath.Join(dir, "catalog.db"), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	position := 1.5
	m := metadata.Metadata{Title: "The Island", TitleSort: "Island, The",
		Authors:     []metadata.SortableName{{Name: "Z. Author", Sort: "Author, Z."}, {Name: "A & B"}},
		Series:      []metadata.Series{{SortableName: metadata.SortableName{Name: "The Arc", Sort: "Arc, The"}, Position: &position}},
		Identifiers: []metadata.Identifier{{Type: "isbn", Value: "0123"}}}
	for i, format := range []string{"EPUB", "PDF"} {
		file := File{Path: "receipt/" + format, Format: format, Size: 42}
		if err := db.AddBook(t.Context(), m, file, fmt.Sprintf("%064x", i+1)); err != nil {
			t.Fatal(err)
		}
		m.Authors = m.Authors[:1]
	}
	var id string
	if err := db.QueryRow("SELECT book_id FROM files WHERE format='EPUB'").Scan(&id); err != nil {
		t.Fatal(err)
	}
	return db, id
}

func TestEditableSnapshot(t *testing.T) {
	db, id := editCatalog(t)
	ctx := t.Context()
	b, err := db.Editable(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	d := b.Draft
	if b.File.Path != "receipt/EPUB" || b.File.Size != 42 || b.File.ID == "" || b.SHA256 != fmt.Sprintf("%064x", 1) ||
		d.Title != "The Island" || d.TitleSort != "Island, The" || d.Revision != 0 ||
		len(b.Identifiers) != 1 || b.Identifiers[0].Value != "0123" ||
		len(d.Authors) != 2 || d.Authors[0].Sort != "Author, Z." || d.Authors[1].Name != "A & B" ||
		b.AuthorUses[d.Authors[0].ID] != 2 || b.AuthorUses[d.Authors[1].ID] != 1 ||
		len(d.Series) != 1 || d.Series[0].Position != "1.5" || d.Series[0].Sort != "Arc, The" || b.SeriesUses[d.Series[0].ID] != 2 {
		t.Fatalf("wrong snapshot: %+v", b)
	}
	var pdf string
	if err := db.QueryRow("SELECT book_id FROM files WHERE format='PDF'").Scan(&pdf); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{pdf, "missing"} {
		if _, err := db.Editable(ctx, key); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("editing %q: %v", key, err)
		}
	}
	if p, err := db.PreviewEdit(ctx, id, d, "3.0"); err != nil || len(p.Changed) != 0 {
		t.Fatal(p, err)
	}
	d.Series[0].Position = "1.10"
	if p, err := db.PreviewEdit(ctx, id, d, "3.0"); err != nil || p.After.Series[0].Position != "1.10" {
		t.Fatal("lost EPUB 3 issue number", p, err)
	}
	slices.Reverse(d.Authors)
	d.Authors[0].Rename = true
	d.Authors[0].Name = "New & Co."
	d.Authors[0].Sort = ""
	d.Series[0].Position = "00.000"
	p, err := db.PreviewEdit(ctx, id, d, "2.0")
	if err != nil || !slices.Equal(p.Changed, []string{"authors", "series"}) || p.After.Authors[0].Sort != "New & Co." ||
		p.After.Series[0].Position != "0" || len(p.Warnings) != 1 {
		t.Fatal(p, err)
	}
	if d.Series[0].Position != "00.000" || d.Authors[0].Sort != "" {
		t.Fatal("preview modified submitted draft")
	}
	after, err := db.Editable(ctx, id)
	if err != nil || !reflect.DeepEqual(after, p.Before) {
		t.Fatal("preview wrote to catalog", err)
	}
	d.Authors = nil
	d.Series = nil
	d.Title = "New title"
	d.TitleSort = ""
	p, err = db.PreviewEdit(ctx, id, d, "3.0")
	if err != nil || p.After.TitleSort != d.Title || len(p.Changed) != 4 {
		t.Fatal(p, err)
	}
}

func TestDraftValidation(t *testing.T) {
	db, id := editCatalog(t)
	ctx := t.Context()
	for _, tc := range []struct {
		name, field string
		edit        func(*EditDraft)
	}{
		{"blank title", "title", func(d *EditDraft) { d.Title = " \t " }},
		{"xml", "title", func(d *EditDraft) { d.TitleSort = "bad\x00" }},
		{"bad unicode", "authors[1]", func(d *EditDraft) { d.Authors[1].Name = "\xff" }},
		{"blank series", "series[0]", func(d *EditDraft) { d.Series[0].Name = " " }},
		{"duplicate author", "authors[1]", func(d *EditDraft) { d.Authors[1] = d.Authors[0] }},
		{"duplicate series", "series[1]", func(d *EditDraft) { d.Series = append(d.Series, d.Series[0]) }},
		{"invalid volume", "series[0].position", func(d *EditDraft) { d.Series[0].Position = "1.2.3" }},
		{"stale revision", "", func(d *EditDraft) { d.Revision++ }},
		{"missing group", "", func(d *EditDraft) { d.Authors[1].ID = 999 }},
		{"alter linked spelling", "", func(d *EditDraft) { d.Authors[1].Name = "Other" }},
		{"rename shared author", "", func(d *EditDraft) { d.Authors[0].Rename = true; d.Authors[0].Sort = "other" }},
		{"rename shared series", "", func(d *EditDraft) { d.Series[0].Rename = true; d.Series[0].Name = "other" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, err := db.Editable(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			tc.edit(&b.Draft)
			_, err = db.PreviewEdit(ctx, id, b.Draft, "3.0")
			var field *FieldError
			if tc.field == "" {
				if !errors.Is(err, ErrEditConflict) {
					t.Fatalf("expected conflict, got %v", err)
				}
			} else if !errors.As(err, &field) || field.Field != tc.field {
				t.Fatalf("expected error on %s, got %v", tc.field, err)
			}
		})
	}
	b, err := db.Editable(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	d := b.Draft
	d.Series = append(d.Series, SeriesSelection{Selection: Selection{SortableName: metadata.SortableName{Name: "The   ARC"}}})
	if _, err = db.PreviewEdit(ctx, id, d, "2.0"); err == nil {
		t.Fatal("allowed multiple series for EPUB 2")
	}
	p, err := db.PreviewEdit(ctx, id, d, "3.0")
	if err != nil || len(p.Warnings) != 3 || p.After.Series[1].ID != 0 || p.After.Series[1].Position != "" {
		t.Fatal(p, err)
	}
}

func TestSuggestions(t *testing.T) {
	db, _ := editCatalog(t)
	ctx := t.Context()
	for i, a := range []metadata.SortableName{
		{Name: "A. D. A."}, {Name: "Lady Ada"}, {Name: "Ada Lovelace"}, {Name: "Other", Sort: "Ada"}, {Name: "ADA"},
	} {
		err := db.AddBook(ctx, metadata.Metadata{Title: "Title", Authors: []metadata.SortableName{a}},
			File{Format: "EPUB", Path: a.Name, Size: 1}, strings.Repeat(fmt.Sprint(i+3), 64))
		if err != nil {
			t.Fatal(err)
		}
	}
	list, err := db.Suggestions(ctx, "authors", " ada ")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, g := range list {
		names = append(names, g.Name)
	}
	if !slices.Equal(names, []string{"ADA", "Other", "Ada Lovelace", "Lady Ada", "A. D. A."}) {
		t.Fatal(names)
	}
	list, err = db.Suggestions(ctx, "series", "ARC, THE")
	if err != nil || len(list) != 1 || list[0].Count != 2 || list[0].Sort != "Arc, The" || list[0].Example != "The Island" {
		t.Fatal(list, err)
	}
	if _, err := db.Suggestions(ctx, "books", ""); err == nil {
		t.Fatal("invalid kind")
	}
}

func TestSuggestionLimit(t *testing.T) {
	db, _ := editCatalog(t)
	ctx := t.Context()
	for i := range 10 {
		name := fmt.Sprintf("Arc %02d", i)
		if _, err := db.Exec("INSERT INTO series(name,sort_name,name_key) VALUES(?,?,?)", name, name, nameKey(name)); err != nil {
			t.Fatal(err)
		}
	}
	list, err := db.Suggestions(ctx, "series", "arc")
	if err != nil || len(list) != 8 || list[0].Name != "The Arc" || list[7].Name != "Arc 06" {
		t.Fatal(list, err)
	}
}

func TestPreviewPreservesLegacyValues(t *testing.T) {
	db, id := editCatalog(t)
	ctx := t.Context()
	if _, err := db.Exec(`
		UPDATE authors SET name=' A & B ',sort_name='  A & B' WHERE name='A & B';
		UPDATE series SET sort_name='Arc, The ';
		UPDATE books SET title=' The Island ',title_sort='Island, The ';
		UPDATE book_series SET position=-1;`); err != nil {
		t.Fatal(err)
	}
	b, err := db.Editable(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	p, err := db.PreviewEdit(ctx, id, b.Draft, "3.0")
	if err != nil || len(p.Changed) != 0 {
		t.Fatalf("unchanged draft: %v, %v", p.Changed, err)
	}
	d := b.Draft
	d.Title = "Corrected"
	p, err = db.PreviewEdit(ctx, id, d, "3.0")
	if err != nil || !slices.Equal(p.Changed, []string{"title"}) || !reflect.DeepEqual(p.After, d) {
		t.Fatalf("title-only edit: %+v, %v", p.After, err)
	}
	d.Series[0].Position = "-2"
	if _, err := db.PreviewEdit(ctx, id, d, "3.0"); err == nil {
		t.Fatal("accepted new negative position")
	}
}

func TestDraftAuthorMatchWarning(t *testing.T) {
	db, id := editCatalog(t)
	b, err := db.Editable(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	for _, rename := range []bool{false, true} {
		mary := Selection{SortableName: metadata.SortableName{Name: "Mary Doe"}}
		if rename {
			mary.ID = b.Draft.Authors[1].ID
			mary.Rename = true
		}
		d := b.Draft
		d.Authors = []Selection{mary, {SortableName: metadata.SortableName{Name: "mary  DOE"}}}
		p, err := db.PreviewEdit(t.Context(), id, d, "3.0")
		if err != nil || !strings.Contains(strings.Join(p.Warnings, " "), "match in this draft") {
			t.Fatal(p.Warnings, err)
		}
	}
}

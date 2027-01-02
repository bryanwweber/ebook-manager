package main

import (
	"context"
	"os"
	"slices"
	"strings"

	"github.com/bryanwweber/ebook-manager/internal/epub"
	"github.com/bryanwweber/ebook-manager/internal/library"
	"github.com/bryanwweber/ebook-manager/internal/metadata"
)

// Compare saved spellings independently of the unsaved form. Expose only
// editable metadata, never file paths, unrelated identifiers or cover data.
type comparisonFields struct {
	Version          string `json:",omitempty"`
	Title, TitleSort string
	Authors, Series  []comparisonName
	ISBNs            []string
}

type comparisonName struct {
	Name, Sort, Position string
}

func catalogFields(d library.EditDraft) comparisonFields {
	values := comparisonFields{Title: d.Title, TitleSort: d.TitleSort}
	for _, a := range d.Authors {
		values.Authors = append(values.Authors, comparisonName{Name: a.Name, Sort: a.Sort})
	}
	for _, s := range d.Series {
		values.Series = append(values.Series, comparisonName{s.Name, s.Sort, s.Position})
	}
	if d.IDs.ISBN != "" {
		values.ISBNs = strings.Split(d.IDs.ISBN, "\n")
	}
	return values
}

func embeddedFields(ctx context.Context, db *library.DB, root *os.Root, b library.EditableBook) *comparisonFields {
	f, download, err := db.OpenDownload(ctx, root, b.File.ID)
	if err != nil {
		return nil
	}
	defer f.Close()
	if download.SHA256 != b.SHA256 {
		return nil
	}
	archive, err := epub.Open(f, download.File.Size)
	if err != nil {
		return nil
	}
	m := metadata.EPUBFields(archive.SupplementaryFields())
	values := comparisonFields{Version: archive.Info().Version, Title: m.Title, TitleSort: m.TitleSort}
	for _, a := range m.Authors {
		values.Authors = append(values.Authors, comparisonName{Name: a.Name, Sort: a.Sort})
	}
	for _, s := range m.Series {
		values.Series = append(values.Series, comparisonName{s.Name, s.Sort, s.PositionText})
	}
	for _, id := range m.Identifiers {
		if id.Type == "isbn" {
			values.ISBNs = append(values.ISBNs, strings.Join(strings.Fields(id.Value), " "))
		}
	}
	slices.Sort(values.ISBNs)
	values.ISBNs = slices.Compact(values.ISBNs)
	return &values
}

// An ebook label is only a candidate. The operator must independently
// confirm the exact EPUB product before adding a number to the draft.
func (e *hardcoverEdition) candidateISBNs() []string {
	if e == nil {
		return nil
	}
	digital := false
	for _, s := range []string{e.Reading.Format, e.Format, e.Physical} {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "epub", "ebook", "e-book", "e book":
			digital = true
		case "", "digital":
		default:
			return nil
		}
	}
	if !digital {
		return nil
	}
	var candidates []string
	for _, s := range []string{e.ISBN13, e.ISBN10} {
		if n, ok := epub.NormalizeISBN(s); ok {
			candidates = append(candidates, n)
		}
	}
	return candidates
}

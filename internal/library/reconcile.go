package library

import (
	"slices"
	"strings"

	"github.com/bryanwweber/ebook-manager/internal/epub"
	"github.com/bryanwweber/ebook-manager/internal/metadata"
)

type FieldChange struct {
	Field, Before, After string
}

// Reconcile plans file changes independently of catalog changes. The review
// digest covers the proposed values, these differences and the source hash.
func (p *EditPreview) Reconcile(source *epub.Archive) error {
	m := metadata.EPUBFields(source.SupplementaryFields())
	version := source.Info().Version
	d := p.After
	var edit epub.Edit
	change := func(field, before, after string) {
		if before != after {
			p.EPUBChanges = append(p.EPUBChanges, FieldChange{field, before, after})
		}
	}
	change("Title", m.Title, d.Title)
	change("Sort title", m.TitleSort, d.TitleSort)
	if len(p.EPUBChanges) > 0 {
		edit.Title, edit.TitleSort = d.Title, d.TitleSort
	}

	authors, err := p.authorEdit(m.Authors)
	if err != nil {
		if slices.Contains(p.Changed, "authors") {
			return err
		}
		p.Warnings = append(p.Warnings, "Unmatched EPUB credits will stay unchanged.")
	} else {
		var before, after []string
		for _, a := range m.Authors {
			before = append(before, credit(a.Name, a.Sort))
		}
		for _, a := range authors {
			after = append(after, credit(a.Name, a.Sort))
		}
		if !slices.Equal(before, after) {
			edit.Authors = authors
			change("Authors", strings.Join(before, "\n"), strings.Join(after, "\n"))
		}
	}

	planned, err := p.seriesEdit(edit, m.Series, version)
	// Imported negative volumes may be left alone but cannot be rewritten.
	if err == nil && slices.ContainsFunc(planned.Series, func(s epub.Series) bool { return strings.HasPrefix(s.Position, "-") }) {
		err = errIncompleteList
	}
	if err != nil {
		if slices.Contains(p.Changed, "series") {
			return err
		}
		p.Warnings = append(p.Warnings, "Unmatched EPUB series will stay unchanged.")
	} else {
		label := func(name, sort, position string) string {
			if version == "3.0" {
				name = credit(name, sort)
			} else if number, ok := epub.VolumePosition(version, position); ok {
				position = number
			}
			if position != "" {
				name += " · Volume " + position
			}
			return name
		}
		var before, after []string
		for _, s := range m.Series {
			before = append(before, label(s.Name, s.Sort, s.PositionText))
		}
		for _, s := range planned.Series {
			after = append(after, label(s.Name, s.Sort, s.Position))
		}
		slices.Sort(before)
		slices.Sort(after)
		if !slices.Equal(before, after) {
			edit.Series = planned.Series
			change("Series", strings.Join(before, "\n"), strings.Join(after, "\n"))
		}
	}

	var old []string
	for _, id := range m.Identifiers {
		if id.Type == "isbn" {
			old = append(old, strings.Join(strings.Fields(id.Value), " "))
		}
	}
	slices.Sort(old)
	before := strings.Join(slices.Compact(old), "\n")
	if before != d.IDs.ISBN {
		values := []string{}
		if d.IDs.ISBN != "" {
			values = strings.Split(d.IDs.ISBN, "\n")
		}
		if err := source.CheckISBNs(values); err != nil {
			if slices.Contains(p.Changed, "isbn") {
				return err
			}
			p.Warnings = append(p.Warnings, "The supplementary EPUB ISBNs cannot be updated safely and will stay unchanged.")
		} else {
			edit.ISBNs = values
			change("Supplementary ISBNs", before, d.IDs.ISBN)
		}
	}
	p.fileEdit = &edit
	return nil
}

func credit(name, sort string) string {
	if sort == "" {
		return name
	}
	return name + " · Sort “" + sort + "”"
}

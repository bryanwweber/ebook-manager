package library

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/bryanwweber/ebook-manager/internal/metadata"
)

// Suggestions retain both original spellings, unlike the folded OPDS sort key.
type Suggestion struct {
	ID int64
	metadata.SortableName
	Count   int
	Example string
}

// Only suggestions ignore punctuation and spacing. These keys never decide
// which identity is attached to an imported book.
func compactKey(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsPunct(r) || unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}

func matchRank(query, compact, name, sort string) int {
	switch {
	case name == query:
		return 1
	case sort == query:
		return 2
	case strings.HasPrefix(name, query) || strings.HasPrefix(sort, query):
		return 3
	case strings.Contains(name, query) || strings.Contains(sort, query):
		return 4
	case compact != "" && (strings.Contains(compactKey(name), compact) || strings.Contains(compactKey(sort), compact)):
		return 5
	}
	return 0
}

// Suggestions includes all identities, even if their only books are PDFs.
// An EPUB can reuse those groups, and their names must be protected too.
func (db *DB) Suggestions(ctx context.Context, kind, query string) ([]Suggestion, error) {
	var statement string
	switch kind {
	case "authors":
		statement = `SELECT a.id,a.name,a.sort_name,a.name_key,count(ba.book_id),coalesce(min(b.title),'')
			FROM authors a LEFT JOIN book_authors ba ON ba.author_id=a.id
			LEFT JOIN books b ON b.id=ba.book_id GROUP BY a.id`
	case "series":
		statement = `SELECT s.id,s.name,s.sort_name,s.name_key,count(bs.book_id),coalesce(min(b.title),'')
			FROM series s LEFT JOIN book_series bs ON bs.series_id=s.id
			LEFT JOIN books b ON b.id=bs.book_id GROUP BY s.id`
	default:
		return nil, fmt.Errorf("unknown group %q", kind)
	}
	rows, err := db.QueryContext(ctx, statement)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	query = nameKey(query)
	compact := compactKey(query)
	type match struct {
		Suggestion
		rank int
	}
	const limit = 8
	best := make([]match, 0, limit+1)
	compare := func(a, b match) int {
		return cmp.Or(cmp.Compare(a.rank, b.rank), cmp.Compare(b.Count, a.Count), strings.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	}
	for rows.Next() {
		var m match
		var key string
		if err := rows.Scan(&m.ID, &m.Name, &m.Sort, &key, &m.Count, &m.Example); err != nil {
			return nil, err
		}
		m.rank = matchRank(query, compact, key, nameKey(m.Sort))
		if m.rank == 0 {
			continue
		}
		i, _ := slices.BinarySearchFunc(best, m, compare)
		if i < limit {
			best = slices.Insert(best, i, m)
			best = best[:min(len(best), limit)]
		}
	}
	out := make([]Suggestion, len(best))
	for i, m := range best {
		out[i] = m.Suggestion
	}
	return out, rows.Err()
}

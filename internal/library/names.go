package library

import (
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// nameKey is only for matching. Never use it as a display or sort value.
func nameKey(s string) string {
	// Folding Greek vowels with accents, for example, can undo NFC.
	spaced := strings.Join(strings.Fields(s), " ")
	return norm.NFC.String(cases.Fold().String(norm.NFC.String(spaced)))
}

// SQLite parameters bind values, not table names. Select a complete set
// of fixed statements for each kind of group.
type groupQueries struct {
	kind, byID, duplicate, match, insert, rename string
}

var authorQueries = groupQueries{
	kind:      "authors",
	byID:      "SELECT name,sort_name,(SELECT count(*) FROM book_authors WHERE author_id=authors.id) FROM authors WHERE id=?",
	duplicate: "SELECT EXISTS(SELECT 1 FROM authors WHERE name_key=? AND id<>?)",
	match:     "SELECT count(*),coalesce(min(id),0) FROM authors WHERE name_key=?",
	insert:    "INSERT INTO authors(name,sort_name,name_key) VALUES(?,?,?)",
	rename:    "UPDATE authors SET name=?,sort_name=?,name_key=? WHERE id=?",
}

var seriesQueries = groupQueries{
	kind:      "series",
	byID:      "SELECT name,sort_name,(SELECT count(*) FROM book_series WHERE series_id=series.id) FROM series WHERE id=?",
	duplicate: "SELECT EXISTS(SELECT 1 FROM series WHERE name_key=? AND id<>?)",
	match:     "SELECT count(*),coalesce(min(id),0) FROM series WHERE name_key=?",
	insert:    "INSERT INTO series(name,sort_name,name_key) VALUES(?,?,?)",
	rename:    "UPDATE series SET name=?,sort_name=?,name_key=? WHERE id=?",
}

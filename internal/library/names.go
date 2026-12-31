package library

import (
	"database/sql"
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
	kind, byID, duplicate, match, insert, rename, allNames, setKey string
}

var authorQueries = groupQueries{
	kind:      "authors",
	byID:      "SELECT name,sort_name,(SELECT count(*) FROM book_authors WHERE author_id=authors.id) FROM authors WHERE id=?",
	duplicate: "SELECT EXISTS(SELECT 1 FROM authors WHERE name_key=? AND id<>?)",
	match:     "SELECT count(*),coalesce(min(id),0) FROM authors WHERE name_key=?",
	insert:    "INSERT INTO authors(name,sort_name,name_key) VALUES(?,?,?)",
	rename:    "UPDATE authors SET name=?,sort_name=?,name_key=? WHERE id=?",
	allNames:  "SELECT id,name FROM authors",
	setKey:    "UPDATE authors SET name_key=? WHERE id=?",
}

var seriesQueries = groupQueries{
	kind:      "series",
	byID:      "SELECT name,sort_name,(SELECT count(*) FROM book_series WHERE series_id=series.id) FROM series WHERE id=?",
	duplicate: "SELECT EXISTS(SELECT 1 FROM series WHERE name_key=? AND id<>?)",
	match:     "SELECT count(*),coalesce(min(id),0) FROM series WHERE name_key=?",
	insert:    "INSERT INTO series(name,sort_name,name_key) VALUES(?,?,?)",
	rename:    "UPDATE series SET name=?,sort_name=?,name_key=? WHERE id=?",
	allNames:  "SELECT id,name FROM series",
	setKey:    "UPDATE series SET name_key=? WHERE id=?",
}

// Read first, then update: mutating a table while iterating it on the same
// SQLite connection can skip or repeat rows.
func (q groupQueries) backfillNames(tx *sql.Tx) error {
	rows, err := tx.Query(q.allNames)
	if err != nil {
		return err
	}
	defer rows.Close()
	keys := make(map[int64]string)
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return err
		}
		keys[id] = nameKey(name)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	update, err := tx.Prepare(q.setKey)
	if err != nil {
		return err
	}
	defer update.Close()
	for id, key := range keys {
		if _, err := update.Exec(key, id); err != nil {
			return err
		}
	}
	return nil
}

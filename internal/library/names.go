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

// Read first, then update: mutating a table while iterating it on the same
// SQLite connection can skip or repeat rows. Table is a migration constant.
func backfillNames(tx *sql.Tx, table string) error {
	rows, err := tx.Query("SELECT id,name FROM " + table)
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
	update, err := tx.Prepare("UPDATE " + table + " SET name_key=? WHERE id=?")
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

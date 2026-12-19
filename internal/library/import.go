package library

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"os"
	"time"
	"uuid"

	"github.com/bryanwweber/ebook-manager/internal/metadata"
)

// AddFulfillment commits the book, file and all relationships together.
// The receipt remains available for a retry if registration fails.
func (db *DB) AddFulfillment(ctx context.Context, m metadata.Metadata, f File, digest string) error {
	id := uuid.New().String()
	var cover string
	committed := false
	if len(m.Cover) > 0 {
		switch m.CoverExt {
		case ".jpg", ".png", ".gif":
		default:
			return errors.New("invalid cover format")
		}
		if err := os.MkdirAll(db.covers, 0700); err != nil {
			return err
		}
		root, err := os.OpenRoot(db.covers)
		if err != nil {
			return err
		}
		defer root.Close()
		// Keep the same portable catalog path as a Calibre export. Only the
		// physical directory changes when the cover store is mounted separately.
		name := id + m.CoverExt
		cover = "covers/" + name
		defer func() {
			if !committed {
				root.Remove(name)
			}
		}()
		if err = root.WriteFile(name, m.Cover, 0600); err != nil {
			return err
		}
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UTC().Format("2006-01-02T15:04:05.000000Z")
	_, err = tx.ExecContext(ctx, `INSERT INTO books(id,title,title_sort,date_added,last_modified,
        description,publisher,publication_date,rating,page_count,cover_path)
        VALUES(?,?,?,?,?,NULLIF(?,''),NULLIF(?,''),NULLIF(?,''),?,NULLIF(?,0),NULLIF(?,''))`,
		id, m.Title, cmp.Or(m.TitleSort, m.Title), now, now, m.Description, m.Publisher, m.PublicationDate, m.Rating, m.PageCount, cover)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO files(id,book_id,format,relative_path,size_bytes,sha256)
        VALUES(?,?,?,?,?,?)`, uuid.New().String(), id, f.Format, f.Path, f.Size, digest); err != nil {
		return err
	}
	for position, author := range m.Authors {
		key, err := namedID(ctx, tx, "authors", author)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO book_authors(book_id,author_id,position)
            VALUES(?,?,?) ON CONFLICT(book_id,author_id) DO NOTHING`, id, key, position); err != nil {
			return err
		}
	}
	for _, series := range m.Series {
		key, err := namedID(ctx, tx, "series", series.SortableName)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO book_series(book_id,series_id,position)
            VALUES(?,?,?) ON CONFLICT DO NOTHING`, id, key, series.Position); err != nil {
			return err
		}
	}
	for _, language := range m.Languages {
		if _, err = tx.ExecContext(ctx, "INSERT INTO book_languages(book_id,language) VALUES(?,?) ON CONFLICT DO NOTHING", id, language); err != nil {
			return err
		}
	}
	for _, identifier := range m.Identifiers {
		if _, err = tx.ExecContext(ctx, "INSERT INTO identifiers(book_id,type,value) VALUES(?,?,?) ON CONFLICT DO NOTHING", id, identifier.Type, identifier.Value); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	committed = true
	return nil
}

// Reuse existing Calibre names without replacing their curated sort values.
// Table is always one of the two literal names above.
func namedID(ctx context.Context, tx *sql.Tx, table string, name metadata.SortableName) (int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx, "SELECT id FROM "+table+" WHERE name=? COLLATE NOCASE ORDER BY id LIMIT 1", name.Name).Scan(&id)
	if !errors.Is(err, sql.ErrNoRows) {
		return id, err
	}
	res, err := tx.ExecContext(ctx, "INSERT INTO "+table+"(name,sort_name) VALUES(?,?)", name.Name, cmp.Or(name.Sort, name.Name))
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

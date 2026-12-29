package library

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"os"
	"strconv"
	"time"
	"uuid"

	"github.com/bryanwweber/ebook-manager/internal/epub"
	"github.com/bryanwweber/ebook-manager/internal/metadata"
)

// Import owns the library writer from the first duplicate/receipt check
// through publication and registration. Call Close on every exit path.
type Import struct{ db *DB }

// Importing is advisory. A save must still acquire the writer itself.
func (db *DB) Importing() bool { return db.importing.Load() }

func (db *DB) BeginImport(ctx context.Context) (*Import, error) {
	if err := db.beginWrite(ctx); err != nil {
		return nil, err
	}
	db.importing.Store(true)
	return &Import{db: db}, nil
}

func (i *Import) Close() {
	if i.db != nil {
		i.db.importing.Store(false)
		i.db.endWrite()
		i.db = nil
	}
}

// AddBook registers a standalone file outside an inbox import.
func (db *DB) AddBook(ctx context.Context, m metadata.Metadata, f File, digest string) error {
	i, err := db.BeginImport(ctx)
	if err != nil {
		return err
	}
	defer i.Close()
	return i.AddBook(ctx, m, f, digest)
}

// AddBook commits the book, file and all relationships together.
// The receipt remains available for a retry if registration fails.
func (i *Import) AddBook(ctx context.Context, m metadata.Metadata, f File, digest string) error {
	db := i.db
	if db == nil {
		return errors.New("import already closed")
	}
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
		// A separate cover mount leaves the catalog path unchanged.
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
	if _, err = tx.ExecContext(ctx, `INSERT INTO files(id,book_id,format,relative_path,size_bytes,sha256,original_sha256)
        VALUES(?,?,?,?,?,?,?)`, uuid.New().String(), id, f.Format, f.Path, f.Size, digest, digest); err != nil {
		return err
	}
	for position, author := range m.Authors {
		key, err := authorQueries.namedID(ctx, tx, author)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO book_authors(book_id,author_id,position)
            VALUES(?,?,?) ON CONFLICT(book_id,author_id) DO NOTHING`, id, key, position); err != nil {
			return err
		}
	}
	for _, series := range m.Series {
		key, err := seriesQueries.namedID(ctx, tx, series.SortableName)
		if err != nil {
			return err
		}
		// Retain dotted positions when available. Old catalogs and imports
		// without a usable spelling fall back to the numeric value.
		text, valid := epub.VolumePosition("3.0", series.PositionText)
		if n, err := strconv.ParseFloat(text, 64); !valid || err != nil || series.Position == nil || n != *series.Position {
			text = ""
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO book_series(book_id,series_id,position,position_text)
            VALUES(?,?,?,NULLIF(?,'')) ON CONFLICT DO NOTHING`, id, key, series.Position, text); err != nil {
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

// Reuse existing names without replacing their curated sort values.
func (q groupQueries) namedID(ctx context.Context, tx *sql.Tx, name metadata.SortableName) (int64, error) {
	key := nameKey(name.Name)
	var id int64
	var count int
	err := tx.QueryRowContext(ctx, q.match, key).Scan(&count, &id)
	if err != nil || count == 1 {
		return id, err
	}
	res, err := tx.ExecContext(ctx, q.insert, name.Name, cmp.Or(name.Sort, name.Name), key)
	if err != nil {
		return 0, err
	}
	id, err = res.LastInsertId()
	if err == nil && count > 1 {
		slog.Warn("Ambiguous imported name, review separate group", "kind", q.kind, "id", id)
	}
	return id, err
}

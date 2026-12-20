// Package library maintains the catalog shared with the offline importer.
package library

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"
	"uuid"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

//go:embed schema.sql
var schema string

type DB struct {
	CatalogID string
	*sql.DB
	covers string
}

func Open(database, covers string) (*DB, error) {
	path, err := filepath.Abs(database)
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, fmt.Errorf("create database directory as UID %d GID %d: %w", os.Geteuid(), os.Getegid(), err)
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(path), RawQuery: "mode=rwc&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	library := &DB{DB: db, covers: covers}
	if err := library.initialize(); err != nil {
		db.Close()
		var sqliteErr *sqlite.Error
		if errors.As(err, &sqliteErr) {
			// Extended SQLite codes carry the primary result in the low byte.
			switch sqliteErr.Code() & 0xff {
			case sqlite3.SQLITE_CANTOPEN, sqlite3.SQLITE_READONLY:
				return nil, fmt.Errorf("open library %q: %w (check that %q is mounted read-write and writable by UID %d GID %d)", path, err, dir, os.Geteuid(), os.Getegid())
			}
		}
		return nil, fmt.Errorf("open library %q: %w", path, err)
	}
	return library, nil
}

func (db *DB) initialize() error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	switch version {
	case 0:
		if _, err := tx.Exec(schema); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO catalog (id) VALUES (?)", uuid.New().String()); err != nil {
			return err
		}
	case 1:
	default:
		return fmt.Errorf("unsupported library schema version %d", version)
	}
	if err := tx.QueryRow("SELECT id FROM catalog").Scan(&db.CatalogID); err != nil {
		return err
	}
	return tx.Commit()
}

type Book struct {
	ID, Title, Sort, Authors string
	Updated                  time.Time
	Files                    []File
}

type File struct {
	ID, Format, Path string
	Size             int64
}

func (db *DB) Books(ctx context.Context) ([]Book, error) {
	rows, err := db.QueryContext(ctx, `SELECT b.id, b.title, b.title_sort, b.last_modified,
        coalesce((SELECT group_concat(a.name, ' & ' ORDER BY ba.position)
            FROM book_authors ba JOIN authors a ON a.id=ba.author_id WHERE ba.book_id=b.id), ''),
        f.id, f.format, f.size_bytes
        FROM books b JOIN files f ON f.book_id=b.id
        ORDER BY b.title_sort COLLATE NOCASE, b.id, f.format`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var books []Book
	for rows.Next() {
		var b Book
		var f File
		var updated string
		if err := rows.Scan(&b.ID, &b.Title, &b.Sort, &updated, &b.Authors, &f.ID, &f.Format, &f.Size); err != nil {
			return nil, err
		}
		if len(books) == 0 || books[len(books)-1].ID != b.ID {
			b.Updated, err = time.Parse(time.RFC3339Nano, updated)
			if err != nil {
				return nil, err
			}
			books = append(books, b)
		}
		last := &books[len(books)-1]
		last.Files = append(last.Files, f)
	}
	return books, rows.Err()
}

func (db *DB) Download(ctx context.Context, id string) (File, string, error) {
	var f File
	var title string
	err := db.QueryRowContext(ctx, `SELECT f.id,f.format,f.relative_path,f.size_bytes,b.title
        FROM files f JOIN books b ON b.id=f.book_id WHERE f.id=?`, id).Scan(&f.ID, &f.Format, &f.Path, &f.Size, &title)
	return f, title, err
}

func (db *DB) HasFile(ctx context.Context, path string) (bool, error) {
	var exists bool
	err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM files WHERE relative_path=?)", path).Scan(&exists)
	return exists, err
}

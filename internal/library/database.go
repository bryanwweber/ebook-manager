// Package library maintains the catalog.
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
	"sync"
	"sync/atomic"
	"uuid"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

//go:embed schema.sql
var schema string

//go:embed v2.sql
var schemaV2 string

type DB struct {
	CatalogID string
	*sql.DB
	covers      string
	importing   atomic.Bool
	writer      chan struct{} // one import, save or startup recovery at a time
	publication sync.RWMutex  // only protects download lookup through file open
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
	library := &DB{DB: db, covers: covers, writer: make(chan struct{}, 1)}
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

// An import can include a network request, so allow a waiting save to
// be canceled without waiting for the current writer to finish.
func (db *DB) beginWrite(ctx context.Context) error {
	select {
	case db.writer <- struct{}{}:
		if err := ctx.Err(); err != nil {
			db.endWrite()
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (db *DB) endWrite() { <-db.writer }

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
		fallthrough
	case 1:
		if _, err := tx.Exec(schemaV2); err != nil {
			return err
		}
		for _, q := range []groupQueries{authorQueries, seriesQueries} {
			if err := q.backfillNames(tx); err != nil {
				return err
			}
		}
		fallthrough
	case 2:
		// Preserve the submitted spelling separately from numeric OPDS order.
		if _, err := tx.Exec(`ALTER TABLE book_series ADD COLUMN position_text TEXT;
			PRAGMA user_version = 3;`); err != nil {
			return err
		}
		fallthrough
	case 3:
		if _, err := tx.Exec(`CREATE TABLE epub_stages (
			operation_id TEXT PRIMARY KEY NOT NULL,
			file_id TEXT NOT NULL REFERENCES files(id),
			relative_path TEXT NOT NULL
		);
		PRAGMA user_version = 4;`); err != nil {
			return err
		}
	case 4:
	default:
		return fmt.Errorf("unsupported library schema version %d", version)
	}
	if err := tx.QueryRow("SELECT id FROM catalog").Scan(&db.CatalogID); err != nil {
		return err
	}
	return tx.Commit()
}

func (db *DB) HasFile(ctx context.Context, path string) (bool, error) {
	var exists bool
	err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM files WHERE relative_path=?)", path).Scan(&exists)
	return exists, err
}

func (db *DB) HasDigest(ctx context.Context, digest string) (bool, error) {
	var exists bool
	err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM files WHERE sha256=? OR original_sha256=?)", digest, digest).Scan(&exists)
	return exists, err
}

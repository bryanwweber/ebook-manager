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
	"uuid"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

//go:embed schema.sql
var schema string

type DB struct {
	CatalogID string
	*sql.DB
	covers      string
	writer      chan struct{} // serialize local publication and saves
	publication sync.RWMutex  // pair download lookup/open with rename through commit
}

func Open(database, covers string) (*DB, error) {
	path, err := filepath.Abs(database)
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0750); err != nil {
		return nil, fmt.Errorf("create database directory as UID %d GID %d: %w", os.Geteuid(), os.Getegid(), err)
	}
	// Reserve SQLite writes at BEGIN so an ADEPT cache write cannot block
	// the upgrade from reader to writer after an EPUB rename. Read-only
	// preview transactions remain deferred.
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(path), RawQuery: "mode=rwc&_txlock=immediate&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	library := &DB{DB: db, covers: covers, writer: make(chan struct{}, 1)}
	if err := library.initialize(); err != nil {
		_ = db.Close()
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

// A canceled request must not run after the active writer finishes.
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
	case 1, 2, 3:
		return fmt.Errorf("library schema version %d needs the v4 release to upgrade first", version)
	case 4:
		var unfinished bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM pending_epub_edits) OR EXISTS(SELECT 1 FROM epub_stages)`).Scan(&unfinished); err != nil {
			return err
		}
		if unfinished {
			return errors.New("unfinished EPUB work: run the v4 release to complete recovery before upgrading")
		}
		if _, err := tx.Exec(`DROP TABLE pending_epub_edits; DROP TABLE epub_stages; PRAGMA user_version = 5;`); err != nil {
			return err
		}
	case 5:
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

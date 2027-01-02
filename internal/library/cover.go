package library

import (
	"context"
	"database/sql"
	"os"
	"path"
	"uuid"
)

// OpenCover resolves the book ID under the configured cover mount. Never
// accept a filename from the browser or follow a link to a different file.
func (db *DB) OpenCover(ctx context.Context, id string) (*os.File, error) {
	parsed, err := uuid.Parse(id)
	if err != nil || parsed.String() != id {
		return nil, sql.ErrNoRows
	}
	var stored string
	err = db.QueryRowContext(ctx, `SELECT b.cover_path FROM books b JOIN files f ON b.id=f.book_id
		WHERE b.id=? AND f.format='EPUB' AND b.cover_path IS NOT NULL`, id).Scan(&stored)
	if err != nil {
		return nil, err
	}
	ext := path.Ext(stored)
	if (ext != ".jpg" && ext != ".png" && ext != ".gif") || stored != "covers/"+id+ext {
		return nil, sql.ErrNoRows
	}
	root, err := os.OpenRoot(db.covers)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	name := id + ext
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 12<<20 {
		return nil, sql.ErrNoRows
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) {
		_ = f.Close()
		return nil, sql.ErrNoRows
	}
	return f, nil
}

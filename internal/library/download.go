package library

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// Download describes one revision of an acquisition link.
type Download struct {
	File          File
	Title, SHA256 string
}

func (db *DB) download(ctx context.Context, id string) (Download, error) {
	var d Download
	f := &d.File
	err := db.QueryRowContext(ctx, `SELECT f.id,f.format,f.relative_path,f.size_bytes,b.title,f.sha256
        FROM files f JOIN books b ON b.id=f.book_id WHERE f.id=?
        AND NOT EXISTS (SELECT 1 FROM pending_epub_edits WHERE file_id=f.id)`, id).Scan(&f.ID, &f.Format, &f.Path, &f.Size, &d.Title, &d.SHA256)
	return d, err
}

func checkBookPath(root *os.Root, name, ext string) (os.FileInfo, error) {
	var original os.FileInfo
	// Reject separators that would change a catalog component on this OS.
	if _, err := filepath.Localize(name); err != nil || !strings.EqualFold(path.Ext(name), ext) {
		return nil, errors.New("invalid book path")
	}
	for part := name; part != "."; part = path.Dir(part) {
		if strings.HasPrefix(path.Base(part), ".") {
			return nil, errors.New("hidden book path")
		}
		info, err := root.Lstat(part)
		if err != nil {
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 || (part == name && !info.Mode().IsRegular()) {
			return nil, errors.New("unsafe book path")
		}
		if part == name {
			original = info
		}
	}
	return original, nil
}

// OpenDownload pins the file and its catalog metadata to the same revision.
// Once open, the descriptor remains valid across a replacement rename.
// The caller must close the returned file.
func (db *DB) OpenDownload(ctx context.Context, root *os.Root, id string) (*os.File, Download, error) {
	db.publication.RLock()
	defer db.publication.RUnlock()
	d, err := db.download(ctx, id)
	if err != nil {
		return nil, Download{}, err
	}
	ext := "." + strings.ToLower(d.File.Format)
	original, err := checkBookPath(root, d.File.Path, ext)
	if err != nil {
		return nil, Download{}, sql.ErrNoRows
	}
	file, err := root.Open(d.File.Path)
	if err != nil {
		return nil, Download{}, sql.ErrNoRows
	}
	info, err := file.Stat()
	if err != nil || !os.SameFile(original, info) || info.Size() != d.File.Size {
		file.Close()
		return nil, Download{}, sql.ErrNoRows
	}
	return file, d, nil
}

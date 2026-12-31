package library

import (
	"context"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"strings"
)

// CleanupEPUBTemps runs before serving requests. A leftover sibling was
// never renamed. Nothing here can repair a missing catalog commit.
func (db *DB) CleanupEPUBTemps(ctx context.Context, root *os.Root) {
	if err := db.cleanupTemps(ctx, root); err != nil {
		slog.Warn("Could not finish EPUB temporary file cleanup", "error", err)
	}
}

func (db *DB) cleanupTemps(ctx context.Context, root *os.Root) error {
	rows, err := db.QueryContext(ctx, "SELECT relative_path FROM files WHERE format='EPUB'")
	if err != nil {
		return err
	}
	defer rows.Close()
	seen := map[string]bool{}
	for rows.Next() {
		var book string
		if err := rows.Scan(&book); err != nil {
			return err
		}
		dir := path.Dir(book)
		if seen[dir] {
			continue
		}
		if _, err := checkBookPath(root, book, ".epub"); err != nil {
			slog.Warn("Skipping EPUB cleanup for unavailable book", "error", err)
			continue
		}
		seen[dir] = true
		entries, err := fs.ReadDir(root.FS(), dir)
		if err != nil {
			slog.Warn("Cannot list EPUB directory", "error", err)
			continue
		}
		for _, e := range entries {
			if !e.Type().IsRegular() || !strings.HasPrefix(e.Name(), ".epub-edit-") || !strings.HasSuffix(e.Name(), ".tmp") {
				continue
			}
			if err := root.Remove(path.Join(dir, e.Name())); err != nil {
				slog.Warn("Cannot remove EPUB temporary file", "error", err)
			}
		}
	}
	return rows.Err()
}

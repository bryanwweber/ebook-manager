package library

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"uuid"

	"github.com/bryanwweber/ebook-manager/internal/epub"
)

// RecoverEPUBEdits runs before starting the inbox or accepting requests.
// Only the service may write the library while it is running.
func (db *DB) RecoverEPUBEdits(ctx context.Context, root *os.Root) error {
	for {
		var operation string
		err := db.QueryRowContext(ctx, "SELECT operation_id FROM pending_epub_edits LIMIT 1").Scan(&operation)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := db.finishEPUBEdit(ctx, root, operation); err != nil {
			return fmt.Errorf("recover EPUB edit %q: %w", operation, err)
		}
	}
}

type fileVersion struct {
	digest string
	size   int64
}

func stageName(id uuid.UUID) string {
	return ".epub-edit-" + id.String() + ".tmp"
}

// The catalog already contains the edit. Never rewrite the metadata or
// increment the revision again, even if the previous rename succeeded.
func (db *DB) finishEPUBEdit(ctx context.Context, root *os.Root, operation string) error {
	id, err := uuid.Parse(operation)
	if err != nil || id == (uuid.UUID{}) || id.String() != operation {
		return errors.New("invalid operation ID")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var name string
	var old, next fileVersion
	err = tx.QueryRowContext(ctx, `SELECT p.relative_path,p.previous_sha256,p.previous_size,
		p.replacement_sha256,p.replacement_size FROM pending_epub_edits p
		JOIN files f ON f.id=p.file_id AND f.book_id=p.book_id
		JOIN books b ON b.id=p.book_id
		WHERE p.operation_id=? AND b.metadata_revision=p.expected_revision+1
		AND f.format='EPUB' AND f.relative_path=p.relative_path
		AND f.sha256=p.replacement_sha256 AND f.size_bytes=p.replacement_size`, operation).
		Scan(&name, &old.digest, &old.size, &next.digest, &next.size)
	if errors.Is(err, sql.ErrNoRows) {
		return errors.New("pending edit does not match catalog")
	}
	if err != nil {
		return err
	}
	// Reject separators that would change a catalog component on this OS.
	if _, err := filepath.Localize(name); err != nil || !strings.EqualFold(path.Ext(name), ".epub") {
		return errors.New("invalid EPUB path")
	}
	for part := name; part != "."; part = path.Dir(part) {
		if strings.HasPrefix(path.Base(part), ".") {
			return errors.New("hidden EPUB path")
		}
		info, err := root.Lstat(part)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return errors.New("symlink in EPUB path")
		}
	}
	dir, err := root.OpenRoot(path.Dir(name))
	if err != nil {
		return err
	}
	defer dir.Close()
	if err := installEPUB(dir, path.Base(name), stageName(id), old, next); err != nil {
		return fmt.Errorf("install %q: %w", name, err)
	}
	result, err := tx.ExecContext(ctx, "DELETE FROM pending_epub_edits WHERE operation_id=?", operation)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return errors.New("pending edit was not cleared")
	}
	return tx.Commit()
}

func installEPUB(dir *os.Root, target, stage string, old, next fileVersion) error {
	current, err := fingerprint(dir, target)
	if err != nil {
		return err
	}
	switch current {
	case next:
		// A successful rename consumes the staging name.
		if _, err := dir.Lstat(stage); !errors.Is(err, fs.ErrNotExist) {
			return errors.New("cannot confirm staging file is absent after rename")
		}
	case old:
		staged, err := fingerprint(dir, stage)
		if err != nil {
			return err
		}
		if staged != next {
			return errors.New("staged EPUB does not match journal")
		}
		if err := dir.Rename(stage, target); err != nil {
			return err
		}
	default:
		return errors.New("current EPUB does not match either journal digest and size")
	}
	// Repeat the sync after an interrupted rename before clearing the row.
	parent, err := dir.Open(".")
	if err != nil {
		return err
	}
	defer parent.Close()
	return parent.Sync()
}

func fingerprint(dir *os.Root, name string) (fileVersion, error) {
	info, err := dir.Lstat(name)
	if err != nil {
		return fileVersion{}, err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > epub.MaxSize {
		return fileVersion{}, errors.New("invalid EPUB file or size")
	}
	f, err := dir.Open(name)
	if err != nil {
		return fileVersion{}, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return fileVersion{}, errors.New("EPUB changed during open")
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, info.Size()+1))
	if err != nil {
		return fileVersion{}, err
	}
	if n != info.Size() {
		return fileVersion{}, errors.New("EPUB changed while reading")
	}
	return fileVersion{hex.EncodeToString(h.Sum(nil)), n}, nil
}

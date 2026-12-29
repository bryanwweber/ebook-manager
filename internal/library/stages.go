package library

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"
	"uuid"
)

// IsEPUBStageName identifies temporary siblings during a receipt retry.
// Only a database reservation authorizes removing a file.
func IsEPUBStageName(name string) bool {
	raw := strings.TrimSuffix(strings.TrimPrefix(name, ".epub-edit-"), ".tmp")
	id, err := uuid.Parse(raw)
	return err == nil && id != (uuid.UUID{}) && name == stageName(id)
}

// Record the operation before creating even an empty file. After a crash
// cleanup is proportional to interrupted saves, not the size of the library.
func (db *DB) createStage(ctx context.Context, dir *os.Root, op uuid.UUID, book File) (*os.File, error) {
	name := stageName(op)
	if _, err := dir.Lstat(name); err == nil {
		return nil, fs.ErrExist
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO epub_stages(operation_id,file_id,relative_path)
		VALUES(?,?,?)`, op.String(), book.ID, book.Path); err != nil {
		return nil, err
	}
	dst, err := dir.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		// Never unlink an entry we could not create exclusively.
		_, release := db.ExecContext(context.WithoutCancel(ctx), "DELETE FROM epub_stages WHERE operation_id=?", op.String())
		return nil, errors.Join(err, release)
	}
	return dst, nil
}

func (db *DB) discardStage(ctx context.Context, dir *os.Root, op uuid.UUID) error {
	name := stageName(op)
	info, err := dir.Lstat(name)
	if err == nil {
		if !info.Mode().IsRegular() {
			return errors.New("unexpected EPUB staging entry")
		}
		if err := dir.Remove(name); err != nil {
			return err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	// A crash after unlink but before this sync can bring the file back.
	if err := syncDirectory(dir); err != nil {
		return err
	}
	result, err := db.ExecContext(ctx, "DELETE FROM epub_stages WHERE operation_id=?", op.String())
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return errors.New("staging reservation was not cleared")
	}
	return nil
}

// Run only at startup, after all journaled replacements have finished.
func (db *DB) cleanupStages(ctx context.Context, root *os.Root) error {
	for {
		var operation, name string
		var current fileVersion
		err := db.QueryRowContext(ctx, `SELECT s.operation_id,s.relative_path,f.sha256,f.size_bytes
			FROM epub_stages s LEFT JOIN files f ON f.id=s.file_id
			AND f.relative_path=s.relative_path AND f.format='EPUB' LIMIT 1`).
			Scan(&operation, &name, &current.digest, &current.size)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := db.cleanupStage(ctx, root, operation, name, current); err != nil {
			return fmt.Errorf("clean up EPUB stage %q: %w", operation, err)
		}
	}
}

func (db *DB) cleanupStage(ctx context.Context, root *os.Root, operation, name string, current fileVersion) error {
	id, err := uuid.Parse(operation)
	if err != nil || id == (uuid.UUID{}) || id.String() != operation {
		return errors.New("invalid staging operation")
	}
	if _, err := checkBookPath(root, name, ".epub"); err != nil {
		return err
	}
	dir, err := root.OpenRoot(path.Dir(name))
	if err != nil {
		return err
	}
	defer dir.Close()
	actual, err := fingerprint(dir, path.Base(name))
	if err != nil {
		return err
	}
	if actual != current {
		return errors.New("original EPUB does not match catalog")
	}
	return db.discardStage(ctx, dir, id)
}

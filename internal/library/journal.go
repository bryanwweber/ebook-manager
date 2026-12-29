package library

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"time"
	"uuid"

	"github.com/bryanwweber/ebook-manager/internal/epub"
)

// queueEPUBEdit commits the catalog change and the obligation to install the
// staged file together. The caller must first sync the verified staging file
// and its directory. On an uncertain commit, consult the journal before
// removing anything. Recovery must finish the rename, never replay the edit.
func (db *DB) queueEPUBEdit(ctx context.Context, preview EditPreview, version string, operation uuid.UUID, digest [sha256.Size]byte, size int64) error {
	b := preview.Before
	replacement := hex.EncodeToString(digest[:])
	if size <= 0 || size > epub.MaxSize || operation == (uuid.UUID{}) || (replacement == b.SHA256 && size != b.File.Size) {
		return errors.New("invalid staged EPUB replacement")
	}
	// Drain lookups that have not opened their file yet. After commit the
	// pending row excludes new lookups until publication is durable.
	db.publication.Lock()
	defer db.publication.Unlock()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UTC().Format("2006-01-02T15:04:05.000000Z")

	// Write first so concurrent saves serialize before reading shared groups.
	// The unique file_id excludes a second operation until recovery finishes.
	result, err := tx.ExecContext(ctx, `INSERT INTO pending_epub_edits
		(operation_id,book_id,file_id,expected_revision,relative_path,previous_sha256,
		 previous_size,replacement_sha256,replacement_size,created_at)
		SELECT ?,b.id,f.id,b.metadata_revision,f.relative_path,f.sha256,f.size_bytes,?,?,?
		FROM books b JOIN files f ON f.book_id=b.id
		WHERE b.id=? AND b.metadata_revision=? AND f.id=? AND f.format='EPUB'
		AND f.relative_path=? AND f.sha256=? AND f.size_bytes=?
		ON CONFLICT DO NOTHING`, operation.String(), replacement, size, now, b.ID, b.Draft.Revision,
		b.File.ID, b.File.Path, b.SHA256, b.File.Size)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return ErrEditConflict
	}

	// Recompute validation and the change list. A new match or a concurrent
	// rename can invalidate a previously reviewed selection.
	current, err := previewEdit(ctx, tx, b.ID, preview.After, version)
	if err != nil {
		return err
	}
	if len(current.Changed) == 0 || !reflect.DeepEqual(current, preview) {
		return ErrEditConflict
	}
	d := current.After
	if slices.Contains(current.Changed, "authors") {
		if err := replaceAuthors(ctx, tx, b.ID, d.Authors); err != nil {
			return err
		}
	}
	if slices.Contains(current.Changed, "series") {
		if err := replaceSeries(ctx, tx, b.ID, d.Series); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE books SET title=?,title_sort=?,last_modified=?,
		metadata_revision=metadata_revision+1 WHERE id=?`, d.Title, d.TitleSort, now, b.ID); err != nil {
		return err
	}
	if replacement == b.SHA256 {
		// Retain the same conflict checks, but never publish a pending row
		// when the on-disk file already represents the requested edit.
		if _, err := tx.ExecContext(ctx, "DELETE FROM pending_epub_edits WHERE operation_id=?", operation.String()); err != nil {
			return err
		}
		return tx.Commit()
	}
	// Transfer ownership to the pending edit in the same transaction.
	if _, err := tx.ExecContext(ctx, "DELETE FROM epub_stages WHERE operation_id=?", operation.String()); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE files SET sha256=?,size_bytes=? WHERE id=?", replacement, size, b.File.ID); err != nil {
		return err
	}
	return tx.Commit()
}

// Save the exact identity chosen during preview. An explicit new group must
// remain distinct even if an existing group has the same normalized name.
func (q groupQueries) saveSelection(ctx context.Context, tx *sql.Tx, g Selection) (int64, error) {
	if g.ID == 0 {
		res, err := tx.ExecContext(ctx, q.insert, g.Name, g.Sort, nameKey(g.Name))
		if err != nil {
			return 0, err
		}
		return res.LastInsertId()
	}
	if g.Rename {
		if _, err := tx.ExecContext(ctx, q.rename, g.Name, g.Sort, nameKey(g.Name), g.ID); err != nil {
			return 0, err
		}
	}
	return g.ID, nil
}

func replaceAuthors(ctx context.Context, tx *sql.Tx, book string, authors []Selection) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM book_authors WHERE book_id=?", book); err != nil {
		return err
	}
	for i, a := range authors {
		id, err := authorQueries.saveSelection(ctx, tx, a)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO book_authors(book_id,author_id,position) VALUES(?,?,?)", book, id, i); err != nil {
			return err
		}
	}
	return nil
}

func replaceSeries(ctx context.Context, tx *sql.Tx, book string, series []SeriesSelection) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM book_series WHERE book_id=?", book); err != nil {
		return err
	}
	for _, s := range series {
		id, err := seriesQueries.saveSelection(ctx, tx, s.Selection)
		if err != nil {
			return err
		}
		var pos sql.NullFloat64
		if s.Position != "" {
			pos.Float64, err = strconv.ParseFloat(s.Position, 64)
			if err != nil {
				return err
			}
			pos.Valid = true
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO book_series(book_id,series_id,position,position_text)
			VALUES(?,?,?,NULLIF(?,''))`, book, id, pos, s.Position); err != nil {
			return err
		}
	}
	return nil
}

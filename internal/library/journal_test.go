package library

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"uuid"

	"github.com/bryanwweber/ebook-manager/internal/metadata"
)

func journalPreview(t *testing.T, db *DB, id string) EditPreview {
	t.Helper()
	book, err := db.Editable(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	d := book.Draft
	d.Title, d.TitleSort = "The Sea", "Sea, The"
	slices.Reverse(d.Authors)
	d.Authors[0].Rename = true
	d.Authors[0].Name = "A. Day"
	d.Authors[0].Sort = "Day, A."
	// An explicit new identity with a matching name is intentional.
	d.Authors = append(d.Authors, Selection{SortableName: metadata.SortableName{Name: "Z.  Author", Sort: "Other"}})
	d.Series[0].Position = "0"
	d.Series = append(d.Series, SeriesSelection{Selection: Selection{SortableName: metadata.SortableName{Name: "Second"}}})
	p, err := db.PreviewEdit(t.Context(), id, d, "3.0")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestJournalSurvivesReopen(t *testing.T) {
	ctx := t.Context()
	db, id := editCatalog(t)
	p := journalPreview(t, db, id)
	op := uuid.New()
	digest := sha256.Sum256([]byte("replacement"))
	var path string
	if err := db.QueryRow("SELECT file FROM pragma_database_list WHERE name='main'").Scan(&path); err != nil {
		t.Fatal(err)
	}
	if err := db.queueEPUBEdit(ctx, p, op, digest, 81); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path, db.covers)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	var count int
	err = reopened.QueryRow(`SELECT count(*) FROM pending_epub_edits p JOIN files f ON f.id=p.file_id
		JOIN books b ON b.id=p.book_id WHERE p.operation_id=? AND p.book_id=? AND p.file_id=?
		AND p.expected_revision=0 AND p.relative_path=f.relative_path
		AND p.previous_sha256=f.original_sha256 AND p.previous_sha256=? AND p.previous_size=42
		AND p.replacement_sha256=f.sha256 AND p.replacement_size=f.size_bytes AND p.created_at=b.last_modified`,
		op.String(), id, p.Before.File.ID, p.Before.SHA256).Scan(&count)
	if err != nil || count != 1 {
		t.Fatal("missing journal", count, err)
	}
	got, err := reopened.Editable(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if got.SHA256 != fmt.Sprintf("%x", digest) || got.File.Size != 81 || got.File.Path != p.Before.File.Path || !slices.Equal(got.Identifiers, p.Before.Identifiers) {
		t.Fatal(got)
	}
	d := got.Draft
	if d.Revision != 1 || d.Title != p.After.Title || d.TitleSort != p.After.TitleSort || len(d.Authors) != 3 || len(d.Series) != 2 ||
		d.Authors[0].ID != p.After.Authors[0].ID || d.Authors[0].SortableName != p.After.Authors[0].SortableName || d.Authors[1] != p.After.Authors[1] ||
		d.Authors[2].ID == d.Authors[1].ID || d.Authors[2].Sort != "Other" || d.Series[0].Position != "0" || d.Series[1].Position != "" || d.Series[1].Name != "Second" {
		t.Fatal(d)
	}
	if _, err := reopened.download(ctx, got.File.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("unpublished download", err)
	}
	var pdf string
	if err := reopened.QueryRow("SELECT id FROM files WHERE format='PDF'").Scan(&pdf); err != nil {
		t.Fatal(err)
	}
	if download, err := reopened.download(ctx, pdf); err != nil || download.Title != "The Island" {
		t.Fatal(download, err)
	}
	d.Title = "Another title"
	next, err := reopened.PreviewEdit(ctx, id, d, "3.0")
	if err != nil {
		t.Fatal(err)
	}
	if err := reopened.queueEPUBEdit(ctx, next, uuid.New(), sha256.Sum256([]byte("another")), 99); !errors.Is(err, ErrEditConflict) {
		t.Fatal("overlapped pending edit", err)
	}
}

func TestJournalRollback(t *testing.T) {
	for name, statement := range map[string]string{
		"late failure":        `CREATE TRIGGER fail BEFORE UPDATE ON files BEGIN SELECT RAISE(ABORT,'injected'); END`,
		"newly shared author": `INSERT INTO book_authors SELECT f.book_id,a.id,1 FROM files f,authors a WHERE f.format='PDF' AND a.name='A & B'`,
		"renamed selection":   `UPDATE authors SET sort_name='Changed' WHERE name='Z. Author'`,
		"new matching series": `INSERT INTO series(name,sort_name,name_key) VALUES('SECOND','SECOND','second')`,
		"stale file":          `UPDATE files SET size_bytes=43`,
		"stale revision":      `UPDATE books SET metadata_revision=1`,
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			db, id := editCatalog(t)
			p := journalPreview(t, db, id)
			if _, err := db.Exec(statement); err != nil {
				t.Fatal(err)
			}
			before, err := db.Editable(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			err = db.queueEPUBEdit(ctx, p, uuid.New(), sha256.Sum256(nil), 90)
			if err == nil || (name != "late failure" && !errors.Is(err, ErrEditConflict)) {
				t.Fatal(err)
			}
			after, err := db.Editable(ctx, id)
			if err != nil || !reflect.DeepEqual(before, after) {
				t.Fatal("partial edit", after, err)
			}
			var count int
			err = db.QueryRow(`SELECT (SELECT count(*) FROM pending_epub_edits)
				+(SELECT count(*) FROM authors WHERE sort_name='Other')
				+(SELECT count(*) FROM series WHERE name='Second')`).Scan(&count)
			if err != nil || count != 0 {
				t.Fatal("leaked journal or group", count, err)
			}
		})
	}
}

func TestJournalCompetingSaves(t *testing.T) {
	db, id := editCatalog(t)
	p := journalPreview(t, db, id)
	start := make(chan struct{})
	results := make(chan error, 2)
	for i := range 2 {
		go func() {
			<-start
			results <- db.queueEPUBEdit(t.Context(), p, uuid.New(), sha256.Sum256([]byte{byte(i)}), 81)
		}()
	}
	close(start)
	a, b := <-results, <-results
	if a == nil {
		a, b = b, a
	}
	if !errors.Is(a, ErrEditConflict) || b != nil {
		t.Fatal(a, b)
	}
}

func TestJournalClearsMemberships(t *testing.T) {
	ctx := t.Context()
	db, id := editCatalog(t)
	b, err := db.Editable(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	d := b.Draft
	d.Authors, d.Series = nil, nil
	p, err := db.PreviewEdit(ctx, id, d, "2.0")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.queueEPUBEdit(ctx, p, uuid.New(), sha256.Sum256(nil), 61); err != nil {
		t.Fatal(err)
	}
	after, err := db.Editable(ctx, id)
	if err != nil || len(after.Draft.Authors) != 0 || len(after.Draft.Series) != 0 || after.Draft.Title != b.Draft.Title {
		t.Fatal(after, err)
	}
	var shared int
	err = db.QueryRow(`SELECT count(*) FROM book_authors a JOIN book_series s ON a.book_id=s.book_id
		WHERE a.author_id=? AND s.series_id=? AND a.book_id<>?`, b.Draft.Authors[0].ID, b.Draft.Series[0].ID, id).Scan(&shared)
	if err != nil || shared != 1 {
		t.Fatal(shared, err)
	}
}

func TestJournalPreservesVolumeText(t *testing.T) {
	for _, position := range []string{"1.10", "4294967296.0", "1.1"} {
		t.Run(position, func(t *testing.T) {
			ctx := t.Context()
			db, id := editCatalog(t)
			b, err := db.Editable(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			b.Draft.Series[0].Position = position
			p, err := db.PreviewEdit(ctx, id, b.Draft, "3.0")
			if err != nil {
				t.Fatal(err)
			}
			if err := db.queueEPUBEdit(ctx, p, uuid.New(), sha256.Sum256(nil), 81); err != nil {
				t.Fatal(err)
			}
			b, err = db.Editable(ctx, id)
			if err != nil || b.Draft.Series[0].Position != position {
				t.Fatal(b, err)
			}
			b.Draft.Title = "Another title"
			if _, err := db.PreviewEdit(ctx, id, b.Draft, "3.0"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

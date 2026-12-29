package library

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bryanwweber/ebook-manager/internal/metadata"
)

func TestMigrateCatalogAndReuseCanonicalGroups(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	path := filepath.Join(dir, "library.db")
	original := strings.Repeat("a", 64)
	current := strings.Repeat("b", 64)
	imported := strings.Repeat("c", 64)

	// Start from a populated v1 database, bypassing the current initializer.
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	if _, err = old.Exec(schema); err != nil {
		t.Fatal(err)
	}
	if _, err = old.Exec(`
        INSERT INTO catalog VALUES(1,'catalog-id');
        INSERT INTO books(id,title,title_sort,date_added,last_modified)
            VALUES ('old','Book','Book','2025-01-01T00:00:00Z','2025-01-01T00:00:00Z');
        INSERT INTO authors VALUES(23,'Émile Zola','Zola, Émile'),(26,'Μαΐα','Μαΐα');
        INSERT INTO authors VALUES(24,'Morgan Smith','Smith, Morgan'),(25,'Morgan Smith','Morgan Smith');
        INSERT INTO series VALUES(42,'L’Été Bleu','Été Bleu');
        INSERT INTO book_authors VALUES('old',23,0);
        INSERT INTO book_series VALUES('old',42,1.5);
        INSERT INTO files VALUES('file-id','old','EPUB','a/book.epub',23,?)`, original); err != nil {
		t.Fatal(err)
	}
	if err = old.Close(); err != nil {
		t.Fatal(err)
	}

	db, err := Open(path, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var version, revision int
	if err = db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 4 {
		t.Fatalf("schema version %d, error %v", version, err)
	}
	var digest string
	if err = db.QueryRow(`SELECT b.metadata_revision, f.original_sha256 FROM books b
        JOIN files f ON f.book_id=b.id JOIN book_authors a ON a.book_id=b.id
        JOIN book_series s ON s.book_id=b.id
        WHERE b.id='old' AND f.id='file-id' AND f.relative_path='a/book.epub'
        AND a.author_id=23 AND s.series_id=42 AND s.position=1.5`).Scan(&revision, &digest); err != nil {
		t.Fatal(err)
	}
	if db.CatalogID != "catalog-id" || revision != 0 || digest != original {
		t.Fatalf("migrated catalog %q, revision %d, digest %q", db.CatalogID, revision, digest)
	}

	book, err := db.Editable(ctx, "old")
	if err != nil || len(book.Draft.Series) != 1 || book.Draft.Series[0].Position != "1.5" {
		t.Fatal(book, err)
	}

	position := 1.1
	m := metadata.Metadata{Title: "Second book",
		Authors: []metadata.SortableName{{Name: " E\u0301MILE\t zola ", Sort: "Ignore this"}},
		Series:  []metadata.Series{{SortableName: metadata.SortableName{Name: "  l’e\u0301te\u0301\u00a0 bleu ", Sort: "Ignore this"}, Position: &position, PositionText: "1.10"}},
	}
	if err = db.AddBook(ctx, m, File{Format: "EPUB", Path: "b/book.epub", Size: 42}, imported); err != nil {
		t.Fatal(err)
	}
	var matches int
	if err = db.QueryRow(`SELECT count(*) FROM files f
        JOIN book_authors ba ON ba.book_id=f.book_id JOIN authors a ON a.id=ba.author_id
        JOIN book_series bs ON bs.book_id=f.book_id JOIN series s ON s.id=bs.series_id
        WHERE f.original_sha256=? AND a.id=23 AND s.id=42 AND bs.position=1.1 AND bs.position_text='1.10'
        AND a.name='Émile Zola' AND a.sort_name='Zola, Émile'
        AND s.name='L’Été Bleu' AND s.sort_name='Été Bleu'`, imported).Scan(&matches); err != nil || matches != 1 {
		t.Fatalf("new import with canonical groups: matches %d, error %v", matches, err)
	}

	// Case folding can produce decomposed characters even from NFC input.
	m.Authors = []metadata.SortableName{{Name: "ΜΑΪ\u0301Α"}}
	if err = db.AddBook(ctx, m, File{Format: "EPUB", Path: "greek/book.epub", Size: 42}, strings.Repeat("f", 64)); err != nil {
		t.Fatal(err)
	}
	groups, err := db.Suggestions(ctx, "authors", "ΜΑΪ\u0301Α")
	if err != nil || len(groups) != 1 || groups[0].ID != 26 || groups[0].Count != 1 {
		t.Fatalf("case-folded Greek name: %+v, %v", groups, err)
	}

	// A shared display name alone cannot distinguish two real people.
	m.Authors = []metadata.SortableName{{Name: "Morgan Smith", Sort: "Morgan S."}}
	if err = db.AddBook(ctx, m, File{Format: "EPUB", Path: "c/book.epub", Size: 42}, strings.Repeat("e", 64)); err != nil {
		t.Fatal(err)
	}
	var authorID int
	if err = db.QueryRow(`SELECT ba.author_id FROM book_authors ba JOIN files f ON f.book_id=ba.book_id WHERE f.relative_path='c/book.epub'`).Scan(&authorID); err != nil || authorID == 24 || authorID == 25 {
		t.Fatalf("ambiguous import: author ID %d, error %v", authorID, err)
	}

	if _, err = db.Exec("UPDATE files SET original_sha256=? WHERE id='file-id'", current); err == nil {
		t.Fatal("changed immutable import digest")
	}
	if _, err = db.Exec("UPDATE files SET sha256=? WHERE id='file-id'", current); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	for digest, want := range map[string]bool{original: true, current: true, imported: true, strings.Repeat("d", 64): false} {
		if ok, err := reopened.HasDigest(ctx, digest); err != nil || ok != want {
			t.Errorf("HasDigest(%q)=%v,%v, want %v", digest, ok, err, want)
		}
	}
}

func TestFailedMigrationKeepsVersionOne(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "library.db")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	// Cause a failure after the files table would have been replaced.
	if _, err := old.Exec(schema + `
		INSERT INTO catalog VALUES(1,'existing');
		INSERT INTO books(id,title,title_sort,date_added,last_modified)
			VALUES ('book','Book','Book','2025-01-01T00:00:00Z','2025-01-01T00:00:00Z');
		INSERT INTO files VALUES('file','book','EPUB','a/book.epub',23,hex(zeroblob(32)));
		CREATE TABLE pending_epub_edits (other TEXT);`); err != nil {
		t.Fatal(err)
	}
	if db, err := Open(path, dir); err == nil {
		db.Close()
		t.Fatal("expected migration to fail")
	}
	var version, newColumns, files int
	if err := old.QueryRow(`SELECT (SELECT user_version FROM pragma_user_version),
		(SELECT count(*) FROM pragma_table_info('files') WHERE name='original_sha256'),
		(SELECT count(*) FROM files WHERE id='file' AND relative_path='a/book.epub')`).Scan(&version, &newColumns, &files); err != nil {
		t.Fatal(err)
	}
	if version != 1 || newColumns != 0 || files != 1 {
		t.Fatalf("partial migration: version %d, new columns %d, files %d", version, newColumns, files)
	}
}

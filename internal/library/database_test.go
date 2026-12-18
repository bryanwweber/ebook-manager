package library

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bryanwweber/ebook-manager/internal/metadata"
)

func TestSchemaAndTransactions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "library #1?")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := os.Stat(filepath.Join(dir, "library.db")); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO book_authors VALUES ('missing',1,0)"); err == nil {
		t.Fatal("foreign keys disabled")
	}
	file := File{Path: "receipt/test.epub", Format: "EPUB", Size: 4}
	if err := db.AddFulfillment(t.Context(), metadata.Metadata{Title: "Test"}, file, "invalid"); err == nil {
		t.Fatal("invalid checksum accepted")
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM books").Scan(&n); err != nil || n != 0 {
		t.Fatal("partial transaction", n, err)
	}
	if _, err := db.Exec("PRAGMA user_version=99"); err != nil {
		t.Fatal(err)
	}
	if next, err := Open(dir); err == nil {
		next.Close()
		t.Fatal("unrecognized database accepted")
	} else if !strings.Contains(err.Error(), "version 99") {
		t.Fatal(err)
	}
}

func TestRollbackCoverAndMetadata(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`CREATE TRIGGER fail_import BEFORE INSERT ON book_languages
      BEGIN SELECT RAISE(ABORT, 'failed insert'); END`); err != nil {
		t.Fatal(err)
	}
	m := metadata.Metadata{Title: "Title", Authors: []metadata.SortableName{{Name: "Author"}},
		Languages: []string{"eng"}, Cover: []byte("image"), CoverExt: ".jpg", PageCount: 5}
	f := File{Path: "receipt/sample.pdf", Format: "PDF", Size: 10}
	if err := db.AddFulfillment(t.Context(), m, f, strings.Repeat("a", 64)); err == nil {
		t.Fatal("expected failure")
	}
	var n int
	if err := db.QueryRow("SELECT (SELECT count(*) FROM authors)+(SELECT count(*) FROM files)+(SELECT count(*) FROM books)").Scan(&n); err != nil || n != 0 {
		t.Fatal("partial metadata", err, n)
	}
	if files, err := os.ReadDir(filepath.Join(dir, "covers")); err != nil || len(files) != 0 {
		t.Fatal("orphaned cover", files, err)
	}
}

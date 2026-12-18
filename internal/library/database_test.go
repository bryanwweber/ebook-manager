package library

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
	if err := db.AddFulfillment(t.Context(), "Test", file, "invalid"); err == nil {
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

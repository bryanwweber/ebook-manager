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
	db, err := Open(filepath.Join(dir, "library.db"), filepath.Join(dir, "covers"))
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
	if next, err := Open(filepath.Join(dir, "library.db"), filepath.Join(dir, "covers")); err == nil {
		next.Close()
		t.Fatal("unrecognized database accepted")
	} else if !strings.Contains(err.Error(), "version 99") {
		t.Fatal(err)
	}
}

func TestADEPTCacheScope(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(filepath.Join(dir, "library.db"), filepath.Join(dir, "covers"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := t.Context()
	cache := db.ADEPTCache("user", "device")
	for range 2 {
		if err := cache.RememberOperator(ctx, "operator"); err != nil {
			t.Fatal(err)
		}
		if err := cache.RememberCertificate(ctx, "license", "cert"); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		cache             ADEPTCache
		operator, license string
		authorized        bool
		cert              string
	}{
		{cache, "operator", "license", true, "cert"},
		{cache, "other", "license", false, "cert"},
		{cache, "operator", "other", true, ""},
		{db.ADEPTCache("other", "device"), "operator", "license", false, ""},
		{db.ADEPTCache("user", "other"), "operator", "license", false, ""},
	} {
		if ok, err := tc.cache.Authorized(ctx, tc.operator); err != nil || ok != tc.authorized {
			t.Errorf("%+v: authorized=%v, error=%v", tc, ok, err)
		}
		if cert, err := tc.cache.Certificate(ctx, tc.license); err != nil || cert != tc.cert {
			t.Errorf("%+v: certificate=%q, error=%v", tc, cert, err)
		}
	}
}

func TestRollbackCoverAndMetadata(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(filepath.Join(dir, "library.db"), filepath.Join(dir, "covers"))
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

func TestStartWithoutImport(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data", "library")
	var catalogID string
	for attempt := range 2 {
		db, err := Open(filepath.Join(dir, "library.db"), filepath.Join(dir, "covers"))
		if err != nil {
			t.Fatal(err)
		}
		if attempt == 0 {
			catalogID = db.CatalogID
		}
		if catalogID == "" || db.CatalogID != catalogID {
			t.Fatalf("catalog ID %q, want %q", db.CatalogID, catalogID)
		}
		var version int
		if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 1 {
			t.Fatalf("startup %d: version %d, error %v", attempt, version, err)
		}
		books, err := db.Books(t.Context())
		if err != nil || len(books) != 0 {
			t.Fatalf("startup %d: expected an empty catalog, got %v, %v", attempt, books, err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		if info, err := os.Stat(filepath.Join(dir, "library.db")); err != nil || info.Size() == 0 {
			t.Fatalf("startup %d: missing or empty database: %v", attempt, err)
		}
	}
}

func TestUnwritableVolume(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0555); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0700)
	if probe, err := os.CreateTemp(dir, "probe"); err == nil {
		probe.Close()
		t.Skip("process can write despite directory permissions")
	}
	db, err := Open(filepath.Join(dir, "library.db"), filepath.Join(dir, "covers"))
	if err == nil {
		db.Close()
		t.Fatal("opened database in unwritable directory")
	}
	for _, want := range []string{filepath.Join(dir, "library.db"), "read-write", "UID", "GID"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("missing %q in startup error: %v", want, err)
		}
	}
}

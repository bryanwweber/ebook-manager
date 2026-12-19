package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bryanwweber/ebook-manager/internal/library"
	"github.com/bryanwweber/ebook-manager/internal/metadata"
)

func TestStorageDefaults(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, key := range []string{"EBOOK_INBOX", "EBOOK_LIBRARY", "EBOOK_DATABASE", "EBOOK_COVERS", "EBOOK_ACTIVATION", "EBOOK_POLL_SECONDS"} {
		t.Setenv(key, "")
	}
	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.inbox != "data/inbox" || cfg.library != "data/library" ||
		cfg.database != "data/library/library.db" || cfg.covers != "data/library/covers" ||
		cfg.activation != filepath.Join(home, ".config/ebook-manager/activation") {
		t.Fatalf("unexpected default storage: %+v", cfg)
	}

	t.Setenv("EBOOK_LIBRARY", "~/collection")
	cfg, err = loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(home, "collection")
	if cfg.library != root || cfg.database != filepath.Join(root, "library.db") || cfg.covers != filepath.Join(root, "covers") {
		t.Fatalf("defaults did not follow EBOOK_LIBRARY: %+v", cfg)
	}
}

func TestSeparateStorage(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("EBOOK_INBOX", "~/tickets")
	t.Setenv("EBOOK_LIBRARY", "~/collection")
	t.Setenv("EBOOK_DATABASE", "~/catalog/db #1.sqlite")
	t.Setenv("EBOOK_COVERS", "~/images/artwork")
	t.Setenv("EBOOK_ACTIVATION", "~/private")
	t.Setenv("EBOOK_POLL_SECONDS", "5")
	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.inbox != filepath.Join(home, "tickets") || cfg.activation != filepath.Join(home, "private") ||
		cfg.library != filepath.Join(home, "collection") || cfg.database != filepath.Join(home, "catalog/db #1.sqlite") ||
		cfg.covers != filepath.Join(home, "images/artwork") {
		t.Fatalf("unexpected storage: %+v", cfg)
	}
	write(t, filepath.Join(cfg.library, "receipt/test.epub"), "book")
	db, err := library.Open(cfg.database, cfg.covers)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	m := metadata.Metadata{Title: "Test", Cover: []byte("cover"), CoverExt: ".png"}
	f := library.File{Path: "receipt/test.epub", Format: "EPUB", Size: 4}
	if err := db.AddFulfillment(t.Context(), m, f, strings.Repeat("a", 64)); err != nil {
		t.Fatal(err)
	}
	var cover string
	if err := db.QueryRow("SELECT cover_path FROM books").Scan(&cover); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(cover, "covers/") {
		t.Fatalf("unexpected catalog path %q", cover)
	}
	got, err := os.ReadFile(filepath.Join(cfg.covers, filepath.Base(cover)))
	if err != nil || string(got) != "cover" {
		t.Fatal("missing cover in configured directory", err)
	}
	if _, err := os.Stat(cfg.database); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"library.db", "covers"} {
		if _, err := os.Stat(filepath.Join(cfg.library, name)); !os.IsNotExist(err) {
			t.Fatalf("unexpected default %s: %v", name, err)
		}
	}
	root, err := os.OpenRoot(cfg.library)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	h := routes(root, db)
	items := entries(t, h)
	if len(items) != 1 || get(h, items[0].Links[0].Href).Body.String() != "book" {
		t.Fatal("download did not use the configured book root")
	}
}

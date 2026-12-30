package main

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bryanwweber/ebook-manager/internal/library"
	"github.com/bryanwweber/ebook-manager/internal/metadata"
)

func TestEditorCover(t *testing.T) {
	covers := t.TempDir()
	db, err := library.Open(filepath.Join(t.TempDir(), "library.db"), covers)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 400, 500))); err != nil {
		t.Fatal(err)
	}
	m := metadata.Metadata{Title: "Covered", CoverExt: ".png", Cover: buf.Bytes()}
	if err := db.AddBook(t.Context(), m, library.File{Format: "EPUB", Path: "book.epub", Size: 42}, strings.Repeat("a", 64)); err != nil {
		t.Fatal(err)
	}
	var id string
	if err := db.QueryRow("SELECT id FROM books").Scan(&id); err != nil {
		t.Fatal(err)
	}
	h := editorHandler(db, nil)
	url := "/manage/covers/" + id
	for _, page := range []string{"/manage/", "/manage/books/" + id} {
		w := get(h, page)
		if !strings.Contains(w.Body.String(), url) || !strings.Contains(w.Header().Get("Content-Security-Policy"), "img-src 'self'") {
			t.Fatal(page, w)
		}
	}
	w := get(h, url)
	cfg, err := png.DecodeConfig(w.Body)
	if err != nil || w.Code != 200 || cfg.Width != 192 || cfg.Height != 240 || w.Header().Get("Content-Type") != "image/png" {
		t.Fatal(cfg, w.Code, err)
	}
	file := filepath.Join(covers, id+".png")
	if err := os.Rename(file, filepath.Join(covers, "other.png")); err != nil {
		t.Fatal(err)
	}
	if w := get(h, url); w.Code != 404 {
		t.Fatal("missing file", w.Code)
	}
	if err := os.Symlink("other.png", file); err != nil {
		t.Fatal(err)
	}
	if w := get(h, url); w.Code != 404 {
		t.Fatal("followed symlink")
	}
	if _, err := db.Exec("UPDATE books SET cover_path='covers/other.png'"); err != nil {
		t.Fatal(err)
	}
	if w := get(h, url); w.Code != 404 {
		t.Fatal("served unrelated file")
	}
}

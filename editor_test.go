package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"uuid"

	"github.com/bryanwweber/ebook-manager/internal/library"
	"github.com/bryanwweber/ebook-manager/internal/metadata"
)

func TestEditorOptIn(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	db := openDB(t, dir)
	for _, value := range []string{"", "false", "true", "yes"} {
		t.Setenv("EBOOK_EDITOR", value)
		cfg, err := loadConfig()
		if (err != nil) != (value == "yes") || cfg.editor != (value == "true") {
			t.Fatal(value, cfg.editor, err)
		}
		h := routes(root, db, cfg.editor)
		for _, path := range []string{"/manage/", "/manage/library.css", "/manage/status.js", "/manage/importing"} {
			w := get(h, path)
			if !cfg.editor {
				if w.Code != 404 {
					t.Fatal(value, path, w.Code)
				}
				continue
			}
			if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
				t.Fatal(path, w)
			}
		}
		if w := get(h, "/opds"); w.Code != 200 || strings.Contains(w.Body.String(), "/manage") {
			t.Fatal(w)
		}
		if w := get(h, "/%6danage/"); w.Code != 404 {
			t.Fatal(w)
		}
	}
}

func TestEditorCatalog(t *testing.T) {
	ctx := t.Context()
	db := openDB(t, t.TempDir())
	h := editorHandler(db)
	check := func(path string, want ...string) string {
		t.Helper()
		w := get(h, path)
		if w.Code != 200 {
			t.Fatal(path, w.Code)
		}
		for _, s := range want {
			if !strings.Contains(w.Body.String(), s) {
				t.Fatalf("missing %q in %s", s, w.Body.String())
			}
		}
		return w.Body.String()
	}
	check("/manage/", "No EPUBs yet")
	position := 1.1
	m := metadata.Metadata{Title: "A <script> & book", TitleSort: "Book, A",
		Authors: []metadata.SortableName{{Name: "Zed", Sort: "Zed, A"}, {Name: "Ada"}},
		Series:  []metadata.Series{{SortableName: metadata.SortableName{Name: "Sea & Sky"}, Position: &position, PositionText: "1.10"}}}
	add := func(format string, n int) {
		t.Helper()
		err := db.AddBook(ctx, m, library.File{Format: format, Path: fmt.Sprintf("private/%d.%s", n, format), Size: 42}, fmt.Sprintf("%064x", n))
		if err != nil {
			t.Fatal(err)
		}
	}
	add("EPUB", 1)
	var id string
	if err := db.QueryRow("SELECT id FROM books").Scan(&id); err != nil {
		t.Fatal(err)
	}
	m = metadata.Metadata{Title: "Private PDF"}
	add("PDF", 2)
	for i := 3; i <= 27; i++ {
		m.Title = fmt.Sprintf("Title %d", i)
		add("EPUB", i)
	}
	if body := check("/manage/", "26 books", `rel="next"`); strings.Contains(body, "Private PDF") || strings.Count(body, "/manage/books/") != 25 {
		t.Fatal(body)
	}
	check("/manage/?page=2", `rel="prev"`, "Page 2")
	check("/manage/?q=ada", "1 book", "Zed &amp; Ada")
	check("/manage/?q=missing", "No EPUBs found")
	check("/manage/?q=Sea+%26+Sky", "A &lt;script&gt; &amp; book", "/manage/books/"+id)
	path := "/manage/books/" + id
	body := check(path+"?q=Sea+%26+Sky", "Book, A", "Zed, A", "Sea &amp; Sky", "1.10", "q=Sea%20%26%20Sky")
	if strings.Contains(body, "<script>") || strings.Contains(body, "private/") || strings.Index(body, "Zed") > strings.Index(body, "Ada") {
		t.Fatal(body)
	}
	for _, bad := range []string{"/manage/books/bad", "/manage/books/" + uuid.New().String(), "/manage/?page=9223372036854775807", "/manage/?page=-1"} {
		if w := get(h, bad); w.Code != 404 {
			t.Fatal(bad, w)
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, nil))
	if w.Code != 405 {
		t.Fatal(w)
	}
	check("/manage/importing", "false")
	imp, err := db.BeginImport(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer imp.Close()
	check("/manage/importing", "true")
	check(path, "Import in progress", "1.10")
	imp.Close()
	check("/manage/importing", "false")
}

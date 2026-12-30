package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"uuid"

	"github.com/bryanwweber/ebook-manager/internal/library"
	"github.com/bryanwweber/ebook-manager/internal/metadata"
)

func TestEditorRoutes(t *testing.T) {
	h := handler(t, t.TempDir())
	for _, path := range []string{"/manage/", "/manage/library.css", "/manage/status.js", "/manage/edit.js", "/manage/authors.js", "/manage/theme.js", "/manage/importing"} {
		w := get(h, path)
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

func TestEditorCatalog(t *testing.T) {
	ctx := t.Context()
	db := openDB(t, t.TempDir())
	h := editorHandler(db, nil)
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

func TestSortTitleIndex(t *testing.T) {
	db := openDB(t, t.TempDir())
	h := editorHandler(db, nil)
	for i := range 31 {
		m := metadata.Metadata{Title: fmt.Sprintf("Hills %d", i)}
		switch i {
		case 0:
			m.Title, m.TitleSort = "The Hobbit", "Hobbit, The"
		case 1:
			m.Title = "1984"
		case 2:
			m.Title = "Été"
		case 3:
			m.Title = "夜"
		case 4:
			m.Title = "Haze"
		}
		format := "EPUB"
		if i == 4 {
			format = "PDF"
		}
		if err := db.AddBook(t.Context(), m, library.File{Format: format, Path: fmt.Sprint(i), Size: 1}, fmt.Sprintf("%064x", i)); err != nil {
			t.Fatal(err)
		}
	}
	for url, want := range map[string][]string{
		"/manage/":                 {"letter=%23", "letter=E", "letter=H", "夜"},
		"/manage/?letter=H":        {"27 books", `rel="next"`, "page=2&amp;letter=H"},
		"/manage/?letter=H&page=2": {"The Hobbit", `rel="prev"`, "page=2&amp;letter=H"},
		"/manage/?letter=E":        {"1 book", "Été"},
		"/manage/?letter=%23":      {"1 book", "1984"},
		"/manage/?letter=H&q=hob":  {"The Hobbit", "q=hob&amp;page=1&amp;letter=H", `aria-current="true"`},
	} {
		w := get(h, url)
		for _, text := range want {
			if w.Code != 200 || !strings.Contains(w.Body.String(), text) {
				t.Errorf("%s missing %q (%d)", url, text, w.Code)
			}
		}
	}
}

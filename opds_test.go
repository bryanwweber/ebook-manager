package main

import (
	"encoding/xml"
	"mime"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"uuid"

	"github.com/bryanwweber/ebook-manager/internal/library"
)

func write(t *testing.T, name, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func openDB(t *testing.T, dir string) *library.DB {
	t.Helper()
	db, err := library.Open(filepath.Join(dir, "library.db"), filepath.Join(dir, "covers"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func handler(t *testing.T, dir string) http.Handler {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return routes(root, openDB(t, dir), false)
}

func get(h http.Handler, url string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", url, nil))
	return w
}

func entries(t *testing.T, h http.Handler) []entry {
	t.Helper()
	const url = "https://books.example/opds/titles"
	w := get(h, url)
	if w.Code != 200 || w.Header().Get("Content-Type") != feedType {
		t.Fatal(w)
	}
	var f feed
	if err := xml.Unmarshal(w.Body.Bytes(), &f); err != nil {
		t.Fatal(err)
	}
	id, ok := strings.CutPrefix(f.ID, "urn:uuid:")
	if _, err := uuid.Parse(strings.TrimSuffix(id, "#/opds/titles")); !ok || err != nil {
		t.Fatalf("bad catalog ID %q", f.ID)
	}
	if f.Updated.IsZero() || f.Author != "Ebook Manager" || len(f.Links) != 3 || f.Links[0].Rel != "self" || f.Links[1].Rel != "start" || f.Links[0].Href != "/opds/titles" || f.Links[1].Href != "/opds" {
		t.Fatalf("bad feed %+v", f)
	}
	return f.Entries
}

func TestCatalog(t *testing.T) {
	dir := t.TempDir()
	h := handler(t, dir)
	if len(entries(t, h)) != 0 {
		t.Fatal("nonempty catalog")
	}
	if get(h, "/books/00000000-0000-4000-8000-000000000000").Code != 404 {
		t.Fatal("unknown ID")
	}
	if get(h, "/books/not-a-uuid").Code != 422 {
		t.Fatal("malformed ID")
	}
	const name = "Qué & <Why>.EPUB"
	for filename, body := range map[string]string{
		name: "epub", "Other.pdf": "pdf", "private.acsm": "ticket",
		".tmp.pdf": "", ".pending/draft.epub": "",
	} {
		write(t, filepath.Join(dir, "Author", filename), body)
	}
	for link, target := range map[string]string{"private.pdf": "Author/private.acsm", "linked": dir} {
		if err := os.Symlink(target, filepath.Join(dir, link)); err != nil {
			t.Fatal(err)
		}
	}
	if len(entries(t, h)) != 0 {
		t.Fatal("loose files appeared in the catalog")
	}
	db := openDB(t, dir)
	const id = "add535cb-8f0e-5ff5-b770-edca7633af7b"
	if _, err := db.Exec(`
        INSERT INTO books(id,title,title_sort,date_added,last_modified) VALUES
          ('b1','Qué & <Why>','Qué','2025-06-01T00:00:00Z','2025-06-01T00:00:00Z'),
          ('b2','The Other','Other, The','2025-06-02T00:00:00Z','2025-06-02T00:00:00Z');
        INSERT INTO authors(id,name,sort_name) VALUES (1,'A','A'),(2,'B','B');
        INSERT INTO book_authors VALUES ('b1',1,1),('b1',2,0);
        INSERT INTO files VALUES
          ('add535cb-8f0e-5ff5-b770-edca7633af7b','b1','EPUB','Author/Qué & <Why>.EPUB',4,hex(zeroblob(32)),hex(zeroblob(32))),
          ('ad5f319b-1ad9-45a0-a0b5-c0db15ca50a2','b2','PDF','Author/Other.pdf',3,hex(zeroblob(32)),hex(zeroblob(32)));
    `); err != nil {
		t.Fatal(err)
	}
	items := entries(t, h)
	if len(items) != 2 || items[0].Title != "The Other" || items[1].Title != "Qué & <Why>" || items[1].Authors == nil || items[1].Authors.Name != "B & A" {
		t.Fatal(items)
	}
	if items[1].ID != "urn:uuid:b1" || items[1].Links[0].Href != "/books/"+id {
		t.Fatal(items[1])
	}
	for i, body := range []string{"pdf", "epub"} {
		item := items[i]
		if item.Links[0].Rel != "http://opds-spec.org/acquisition" || item.Links[0].Length == nil || *item.Links[0].Length != int64(len(body)) {
			t.Fatal(item)
		}
		w := get(h, item.Links[0].Href)
		if w.Code != 200 || w.Body.String() != body || w.Header().Get("Content-Type") != []string{"application/pdf", "application/epub+zip"}[i] {
			t.Fatal(w)
		}
		disposition, params, err := mime.ParseMediaType(w.Header().Get("Content-Disposition"))
		if err != nil || disposition != "attachment" || params["filename"] != []string{"The Other.pdf", "Qué & <Why>.epub"}[i] {
			t.Fatal(w.Header())
		}
	}
	req := httptest.NewRequest("GET", items[1].Links[0].Href, nil)
	req.Header.Set("Range", "bytes=1-2")
	req.Header.Set("If-Range", get(h, items[1].Links[0].Href).Header().Get("ETag"))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 206 || w.Body.String() != "pu" {
		t.Fatal(w)
	}
	req.Header.Set("If-Range", `"obsolete"`)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 200 || w.Body.String() != "epub" || w.Header().Get("ETag") == "" {
		t.Fatal(w)
	}
	if _, err := db.Exec(`INSERT INTO files VALUES ('ee70ad7b-1cc4-4718-8539-16a20e10f54c','b1','PDF','Author/second.pdf',3,hex(zeroblob(32)),hex(zeroblob(32)))`); err != nil {
		t.Fatal(err)
	}
	items = entries(t, h)
	if len(items) != 2 || len(items[1].Links) != 2 || get(h, items[1].Links[1].Href).Code != 404 {
		t.Fatal(items)
	}
	if err := os.Symlink("Other.pdf", filepath.Join(dir, "Author", "second.pdf")); err != nil {
		t.Fatal(err)
	}
	if get(h, items[1].Links[1].Href).Code != 404 {
		t.Fatal("followed symlink")
	}

}

func TestConfig(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("EBOOK_ACTIVATION", "~/private")
	for _, bad := range []string{"NaN", "0", "-1", "+Inf", "1e30", "nonsense", "1e-15"} {
		t.Setenv("EBOOK_POLL_SECONDS", bad)
		if _, err := loadConfig(); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	t.Setenv("EBOOK_POLL_SECONDS", "0.02")
	c, err := loadConfig()
	if err != nil || c.activation != filepath.Join(os.Getenv("HOME"), "private") || c.interval.Milliseconds() != 20 {
		t.Fatalf("%+v %v", c, err)
	}
}

func TestCatalogNavigation(t *testing.T) {
	dir := t.TempDir()
	db := openDB(t, dir)
	h := handler(t, dir)
	check := func(path, typ string, want ...string) feed {
		t.Helper()
		w := get(h, path)
		var f feed
		if w.Code != 200 || w.Header().Get("Content-Type") != typ || xml.Unmarshal(w.Body.Bytes(), &f) != nil {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		if len(f.Links) != 3 || f.Links[0] != (link{Rel: "self", Href: path, Type: typ}) || f.Links[1] != (link{Rel: "start", Href: "/opds", Type: navigationType}) || f.Links[2] != (link{Rel: "search", Href: "/opds/search?q={searchTerms}", Type: feedType}) {
			t.Fatalf("%s: links %+v", path, f.Links)
		}
		var got []string
		for _, item := range f.Entries {
			got = append(got, item.Title)
			if len(item.Links) == 0 || typ == navigationType && item.Links[0].Rel != "subsection" {
				t.Fatalf("bad links %+v", item)
			}
		}
		if !slices.Equal(got, want) {
			t.Fatalf("%s: got %v, want %v", path, got, want)
		}
		return f
	}
	check("/opds", navigationType)
	if _, err := db.Exec(`
 INSERT INTO books(id,title,title_sort,date_added,last_modified,rating) VALUES
 ('a','Alpha','Alpha','2025-01-01T00:00:00Z','2026-01-01T00:00:00Z',NULL),
 ('b','Beta','Beta','2025-01-03T00:00:00Z','2025-01-03T00:00:00Z',NULL),
 ('c','Café','Café','2025-01-02T00:00:00Z','2025-01-02T00:00:00Z',NULL),
 ('d','Missing','Missing','2025-01-04T00:00:00Z','2025-01-04T00:00:00Z',10);
 INSERT INTO files SELECT id,id,'PDF',id||'.pdf',1,hex(zeroblob(32)),hex(zeroblob(32)) FROM books WHERE id!='d';
 INSERT INTO files VALUES ('e','a','EPUB','a.epub',1,hex(zeroblob(32)),hex(zeroblob(32)));`); err != nil {
		t.Fatal(err)
	}
	check("/opds", navigationType, "Recently Added", "By Title")
	if _, err := db.Exec(`
 INSERT INTO authors(id,name,sort_name) VALUES (1,'Alice Z','Z, Alice'),(2,'Bob A','A, Bob');
 INSERT INTO book_authors VALUES ('a',1,0),('a',2,1),('b',1,0),('d',2,0);
 INSERT INTO series(id,name,sort_name) VALUES (1,'Wind & Rain','Wind & Rain');
 INSERT INTO book_series(book_id,series_id,position) VALUES ('a',1,NULL),('b',1,2),('c',1,1.5);
 UPDATE books SET rating=9 WHERE id='a';
 UPDATE books SET rating=10 WHERE id='b';`); err != nil {
		t.Fatal(err)
	}
	root := check("/opds", navigationType, "Recently Added", "By Title", "By Author", "By Series", "By Rating")
	follow := func(f feed, i int, want ...string) feed {
		t.Helper()
		l := f.Entries[i].Links[0]
		return check(l.Href, l.Type, want...)
	}
	follow(root, 0, "Beta", "Café", "Alpha")
	follow(root, 1, "Alpha", "Beta", "Café")
	authors := follow(root, 2, "Bob A (1)", "Alice Z (2)")
	follow(authors, 0, "Alpha")
	follow(authors, 1, "Alpha", "Beta")
	series := follow(root, 3, "Wind & Rain (3)")
	follow(series, 0, "Café", "Beta", "Alpha")
	ratings := follow(root, 4, "5 stars (1)", "4.5 stars (1)")
	follow(ratings, 1, "Alpha")
	check("/opds/search?q=CAF%C3%89", feedType, "Café")
	check("/opds/search?q=bob", feedType, "Alpha")
	check("/opds/search?q=wind+%26+rain", feedType, "Alpha", "Beta", "Café")
	check("/opds/search?q=%25", feedType)
	for _, path := range []string{"/opds/other", "/opds/titles/1", "/opds/authors/999", "/opds/series/bad", "/opds/ratings/11"} {
		if w := get(h, path); w.Code != 404 {
			t.Errorf("%s: %d", path, w.Code)
		}
	}
}

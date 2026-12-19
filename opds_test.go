package main

import (
	"encoding/xml"
	"mime"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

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

func handler(t *testing.T, dir string, proxies ...string) http.Handler {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return routes(root, openDB(t, dir), proxies...)
}

func get(h http.Handler, url string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", url, nil))
	return w
}

func entries(t *testing.T, h http.Handler) []entry {
	t.Helper()
	const url = "https://books.example/opds"
	w := get(h, url)
	if w.Code != 200 || w.Header().Get("Content-Type") != feedType {
		t.Fatal(w)
	}
	var f feed
	if err := xml.Unmarshal(w.Body.Bytes(), &f); err != nil {
		t.Fatal(err)
	}
	if f.ID != url || f.Updated.IsZero() || f.Author != "Ebook Manager" || len(f.Links) != 2 || f.Links[0].Rel != "self" || f.Links[1].Rel != "start" {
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
        INSERT INTO authors VALUES (1,'A','A'),(2,'B','B');
        INSERT INTO book_authors VALUES ('b1',1,1),('b1',2,0);
        INSERT INTO files VALUES
          ('add535cb-8f0e-5ff5-b770-edca7633af7b','b1','EPUB','Author/Qué & <Why>.EPUB',4,hex(zeroblob(32))),
          ('ad5f319b-1ad9-45a0-a0b5-c0db15ca50a2','b2','PDF','Author/Other.pdf',3,hex(zeroblob(32)));
    `); err != nil {
		t.Fatal(err)
	}
	items := entries(t, h)
	if len(items) != 2 || items[0].Title != "The Other" || items[1].Title != "Qué & <Why>" || items[1].Authors == nil || items[1].Authors.Name != "B & A" {
		t.Fatal(items)
	}
	if items[1].ID != "urn:uuid:b1" || items[1].Links[0].Href != "https://books.example/books/"+id {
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
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 206 || w.Body.String() != "pu" {
		t.Fatal(w)
	}
	if _, err := db.Exec(`INSERT INTO files VALUES ('ee70ad7b-1cc4-4718-8539-16a20e10f54c','b1','PDF','Author/second.pdf',3,hex(zeroblob(32)))`); err != nil {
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

func TestForwardedCatalog(t *testing.T) {
	h := handler(t, t.TempDir(), "192.0.2.1")
	for _, tc := range []struct{ peer, proto, host, want string }{
		{"192.0.2.1", "https", "books.example:8443", "https://books.example:8443/opds"},
		{"192.0.2.2", "https", "spoof.example", "http://internal/opds"},
		{"192.0.2.1", "ftp", "bad.example/path", "http://internal/opds"},
	} {
		r := httptest.NewRequest("GET", "http://internal/opds", nil)
		r.RemoteAddr = tc.peer + ":1234"
		r.Header.Set("X-Forwarded-Proto", tc.proto)
		r.Header.Set("X-Forwarded-Host", tc.host)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var f feed
		if err := xml.Unmarshal(w.Body.Bytes(), &f); err != nil || f.ID != tc.want {
			t.Errorf("peer %s: got %q, want %q (error %v)", tc.peer, f.ID, tc.want, err)
		}
	}
}

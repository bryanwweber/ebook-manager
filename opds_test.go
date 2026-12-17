package main

import (
	"encoding/xml"
	"mime"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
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

func handler(t *testing.T, dir string) http.Handler {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return routes(root)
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
	items := entries(t, h)
	if len(items) != 2 || items[0].Title != "Other" || items[1].Title != "Qué & <Why>" {
		t.Fatal(items)
	}
	const id = "add535cb-8f0e-5ff5-b770-edca7633af7b"
	if items[1].ID != "urn:uuid:"+id || items[1].Link.Href != "https://books.example/books/"+id {
		t.Fatal(items[1])
	}
	for i, body := range []string{"pdf", "epub"} {
		item := items[i]
		if item.Link.Rel != "http://opds-spec.org/acquisition" || item.Link.Length == nil || *item.Link.Length != int64(len(body)) {
			t.Fatal(item)
		}
		w := get(h, item.Link.Href)
		if w.Code != 200 || w.Body.String() != body || w.Header().Get("Content-Type") != []string{"application/pdf", "application/epub+zip"}[i] {
			t.Fatal(w)
		}
		disposition, params, err := mime.ParseMediaType(w.Header().Get("Content-Disposition"))
		if err != nil || disposition != "attachment" || params["filename"] != []string{"Other.pdf", name}[i] {
			t.Fatal(w.Header())
		}
	}
	req := httptest.NewRequest("GET", items[1].Link.Href, nil)
	req.Header.Set("Range", "bytes=1-2")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 206 || w.Body.String() != "pu" {
		t.Fatal(w)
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

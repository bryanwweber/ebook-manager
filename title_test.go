package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/bryanwweber/ebook-manager/internal/epub"
	"github.com/bryanwweber/ebook-manager/internal/library"
	"github.com/bryanwweber/ebook-manager/internal/metadata"
)

func editorFixture(t *testing.T, version string) (*library.DB, *os.Root, http.Handler, string) {
	return editorWithMetadata(t, version, "one", `<meta name="calibre:title_sort" content="Old"/><meta name="calibre:author_sort" content="Ada"/>`)
}

func editorWithMetadata(t *testing.T, version, primary, extra string) (*library.DB, *os.Root, http.Handler, string) {
	t.Helper()
	dir := t.TempDir()
	db := openDB(t, dir)
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	h := routes(root, db)
	data := sampleEPUB(t, map[string]string{
		"META-INF/container.xml": `<container xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="text/book.opf"/></rootfiles></container>`,
		"text/book.opf": `<package xmlns="http://www.idpf.org/2007/opf" version="` + version + `" unique-identifier="id"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:identifier id="id">` + primary + `</dc:identifier><dc:title>Old</dc:title><dc:creator>Ada</dc:creator>` + extra + `</metadata>
        <manifest><item id="c" href="chapter.xhtml" media-type="application/xhtml+xml"/></manifest>
        <spine><itemref idref="c"/></spine></package>`,
	})
	write(t, filepath.Join(dir, "one.epub"), data)
	ctx := t.Context()
	m, err := metadata.Extract(strings.NewReader(data), int64(len(data)), "EPUB")
	if err != nil {
		t.Fatal(err)
	}
	if err = db.AddBook(ctx, m, library.File{Format: "EPUB", Path: "one.epub", Size: int64(len(data))}, fmt.Sprintf("%x", sha256.Sum256([]byte(data)))); err != nil {
		t.Fatal(err)
	}
	var id string
	if err = db.QueryRow("SELECT id FROM books").Scan(&id); err != nil {
		t.Fatal(err)
	}
	return db, root, h, id
}

func TestTitleEditor(t *testing.T) {
	for _, version := range []string{"2.0", "3.0"} {
		t.Run(version, func(t *testing.T) {
			db, root, h, id := editorFixture(t, version)
			ctx := t.Context()
			before, err := db.Editable(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			form := url.Values{"revision": {strconv.FormatInt(before.Draft.Revision, 10)}, "title": {"  "}, "sort": {""}, "authors": {"ignore me"}}
			headers := http.Header{"Content-Type": {"application/x-www-form-urlencoded"}, "X-Editor": {"1"}}
			post := func(action string, want int) string {
				t.Helper()
				r := httptest.NewRequest("POST", "/manage/books/"+id+"/"+action, strings.NewReader(form.Encode()))
				r.Header = headers.Clone()
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				if w.Code != want {
					t.Fatalf("%s got %d %q, want %d", action, w.Code, w.Body.String(), want)
				}
				return w.Body.String()
			}
			post("preview", 422)
			form.Set("title", "Old")
			post("preview", 422)
			form.Set("title", " The <New> & Better ")
			form.Set("sort", " <New> & Better, The ")
			post("save", 409)
			imp, err := db.BeginImport(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer imp.Close()
			var review editReview
			body := post("preview", 200)
			if err = json.Unmarshal([]byte(body), &review); err != nil || review.Title != "The <New> & Better" || review.Sort != "<New> & Better, The" || review.Version != version || review.Review == "" || strings.Contains(body, "one.epub") {
				t.Fatal(body, err)
			}
			form.Set("review", review.Review)
			headers.Del("X-Editor")
			post("save", 403)
			headers.Set("X-Editor", "1")
			headers.Set("Sec-Fetch-Site", "cross-site")
			post("save", 403)
			headers.Del("Sec-Fetch-Site")
			imp.Close()
			form.Set("sort", "different")
			post("save", 409)
			current, err := db.Editable(ctx, id)
			if err != nil || current.Draft.Revision != before.Draft.Revision || current.SHA256 != before.SHA256 {
				t.Fatal(current, err)
			}
			form.Set("sort", review.Sort)
			post("save", 204)
			var latest currentEdit
			if err := json.Unmarshal([]byte(post("save", 409)), &latest); err != nil || latest.Title != review.Title || latest.Sort != review.Sort || latest.Revision != strconv.FormatInt(before.Draft.Revision+1, 10) {
				t.Fatal(latest, err)
			}
			current, err = db.Editable(ctx, id)
			if err != nil || current.Draft.Revision != before.Draft.Revision+1 || current.Draft.Title != review.Title || current.Draft.TitleSort != review.Sort || current.Draft.Authors[0].Name != "Ada" {
				t.Fatal(current, err)
			}
			src, _, err := db.OpenDownload(ctx, root, current.File.ID)
			if err != nil {
				t.Fatal(err)
			}
			defer src.Close()
			info, err := epub.Inspect(src, current.File.Size)
			if err != nil || info.Version != version {
				t.Fatal(info, err)
			}
			after, err := metadata.Extract(src, current.File.Size, "EPUB")
			if err != nil || after.Title != review.Title || after.TitleSort != review.Sort || after.Authors[0].Name != "Ada" {
				t.Fatal(after, err)
			}
			download := get(h, "/books/"+current.File.ID)
			if download.Code != 200 || download.Header().Get("ETag") != strconv.Quote(current.SHA256) || int64(download.Body.Len()) != current.File.Size || fmt.Sprintf("%x", sha256.Sum256(download.Body.Bytes())) != current.SHA256 {
				t.Fatal("download did not follow save")
			}

		})
	}
}

func TestReconcileOnReview(t *testing.T) {
	for _, version := range []string{"2.0", "3.0"} {
		t.Run(version, func(t *testing.T) {
			db, root, h, id := editorWithMetadata(t, version, "one", "")
			if _, err := db.Exec("UPDATE books SET title='Catalog', title_sort='Filing'"); err != nil {
				t.Fatal(err)
			}
			form := url.Values{"revision": {"0"}, "title": {"Catalog"}, "sort": {"Filing"}}
			post := editPoster(t, h, id, form)
			p := post("preview", 200)
			if len(p.Changed) != 0 || len(p.EPUBChanges) != 3 || p.EPUBChanges[0] != (library.FieldChange{Field: "Title", Before: "Old", After: "Catalog"}) {
				t.Fatal(p)
			}
			form.Set("hardcover_book", "42")
			post("save", 409)
			p = post("preview", 200)
			if len(p.Changed) != 1 || p.CatalogOnly {
				t.Fatal(p)
			}
			post("save", 204)
			post("preview", 422)
			data, err := root.ReadFile("one.epub")
			if err != nil {
				t.Fatal(err)
			}
			m, err := metadata.Extract(strings.NewReader(string(data)), int64(len(data)), "EPUB")
			if err != nil || m.Title != "Catalog" || m.TitleSort != "Filing" || m.Authors[0].Sort != "Ada" {
				t.Fatal(m, err)
			}
			if _, err := db.Exec("UPDATE books SET title='Corrected'"); err != nil {
				t.Fatal(err)
			}
			form.Set("title", "Corrected")
			post("preview", 200)
			post("save", 204)
			post("preview", 422)
			if _, err := db.Exec("UPDATE books SET title='Catalog'"); err != nil {
				t.Fatal(err)
			}
			if !post("preview", 200).CatalogOnly {
				t.Fatal("copying EPUB title should only change catalog")
			}
		})
	}
}

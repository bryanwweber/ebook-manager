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

func TestTitleEditor(t *testing.T) {
	for _, version := range []string{"2.0", "3.0"} {
		t.Run(version, func(t *testing.T) {
			dir := t.TempDir()
			db := openDB(t, dir)
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			h := routes(root, db)
			data := sampleEPUB(t, map[string]string{
				"META-INF/container.xml": `<container xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="text/book.opf"/></rootfiles></container>`,
				"text/book.opf": `<package xmlns="http://www.idpf.org/2007/opf" version="` + version + `" unique-identifier="id"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:identifier id="id">one</dc:identifier><dc:title>Old</dc:title><dc:creator>Ada</dc:creator></metadata>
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
			var review titleReview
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
			post("save", 423)
			imp.Close()
			form.Set("sort", "different")
			post("save", 409)
			current, err := db.Editable(ctx, id)
			if err != nil || current.Draft.Revision != before.Draft.Revision || current.SHA256 != before.SHA256 {
				t.Fatal(current, err)
			}
			form.Set("sort", review.Sort)
			post("save", 204)
			post("save", 409)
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
		})
	}
}

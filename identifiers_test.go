package main

import (
	"bytes"
	"net/url"
	"os"
	"slices"
	"testing"

	"github.com/bryanwweber/ebook-manager/internal/library"
	"github.com/bryanwweber/ebook-manager/internal/metadata"
)

func TestIdentifierEditor(t *testing.T) {
	for _, version := range []string{"2.0", "3.0"} {
		t.Run(version, func(t *testing.T) {
			db, root, h, id := editorFixture(t, version)
			form := url.Values{"revision": {"0"}, "title": {"Old"}, "sort": {"Old"}}
			post := editPoster(t, h, id, form)
			for field, bad := range map[string]string{"isbn": "9780306406158", "hardcover_book": "-1", "hardcover_edition": "0"} {
				form.Set(field, bad)
				post("preview", 422)
				form.Del(field)
			}
			form["isbn"] = []string{"0306406152", "9780306406157"}
			post("preview", 400)
			form.Del("isbn")
			old, err := root.Stat("one.epub")
			if err != nil {
				t.Fatal(err)
			}
			form.Set("hardcover_book", " 123 ")
			if p := post("preview", 200); !p.CatalogOnly || p.IDs.HardcoverBook != "123" {
				t.Fatal(p)
			}
			form.Set("hardcover_book", "124")
			post("save", 409)
			post("preview", 200)
			post("save", 204)
			now, err := root.Stat("one.epub")
			if err != nil || !os.SameFile(old, now) {
				t.Fatal("provider-only save replaced file", err)
			}
			form.Del("hardcover_book")
			form.Set("hardcover_edition", "456")
			form.Set("isbn", "0-306-40615-2")
			form.Set("title", "Updated")
			if p := post("preview", 200); p.CatalogOnly || p.IDs.ISBN != "0306406152" {
				t.Fatal(p)
			}
			post("save", 204)
			check := func(ids library.BookIDs) {
				t.Helper()
				b, err := db.Editable(t.Context(), id)
				if err != nil || b.Draft.IDs != ids {
					t.Fatal(b, err)
				}
				data, err := root.ReadFile("one.epub")
				if err != nil {
					t.Fatal(err)
				}
				m, err := metadata.Extract(bytes.NewReader(data), int64(len(data)), "EPUB")
				want := []metadata.Identifier{{Type: "other", Value: "one"}}
				if ids.ISBN != "" {
					want = append(want, metadata.Identifier{Type: "isbn", Value: ids.ISBN})
				}
				if err != nil || !slices.Equal(m.Identifiers, want) || m.Title != "Updated" {
					t.Fatal(m, err)
				}
			}
			check(library.BookIDs{ISBN: "0306406152", HardcoverBook: "124", HardcoverEdition: "456"})
			form.Set("isbn", "9780306406157")
			form.Set("hardcover_edition", "")
			post("preview", 200)
			post("save", 204)
			check(library.BookIDs{ISBN: "9780306406157", HardcoverBook: "124"})
			form.Set("isbn", "")
			form.Set("hardcover_book", "")
			post("preview", 200)
			post("save", 204)
			check(library.BookIDs{})
		})
	}
}

func TestMultipleISBNs(t *testing.T) {
	db, _, h, id := editorFixture(t, "3.0")
	if _, err := db.Exec("INSERT INTO identifiers VALUES (?,'isbn','0306406152'),(?,'isbn','9780306406157')", id, id); err != nil {
		t.Fatal(err)
	}
	page := get(h, "/manage/books/"+id)
	for _, value := range []string{"0306406152", "9780306406157"} {
		if !bytes.Contains(page.Body.Bytes(), []byte(value)) {
			t.Fatal(page.Body.String())
		}
	}
	form := url.Values{"revision": {"0"}, "title": {"Old"}, "sort": {"Old"}, "isbn": {"080442957X"}}
	post := editPoster(t, h, id, form)
	post("preview", 422)
	form.Del("isbn")
	form.Set("hardcover_book", "12")
	post("preview", 200)
	post("save", 204)
	b, err := db.Editable(t.Context(), id)
	if err != nil || len(b.MultipleISBNs) != 2 || b.Draft.IDs.ISBN != "" {
		t.Fatal(b, err)
	}
}

package main

import (
	"bytes"
	"net/url"
	"os"
	"slices"
	"testing"

	"github.com/bryanwweber/ebook-manager/internal/epub"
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
	db, root, h, id := editorFixture(t, "3.0")
	form := url.Values{"revision": {"0"}, "title": {"Old"}, "sort": {"Old"}, "isbn": {"9780306406157\r\n0-306-40615-2"}}
	post := editPoster(t, h, id, form)
	if p := post("preview", 200); p.IDs.ISBN != "0306406152\n9780306406157" {
		t.Fatal(p)
	}
	post("save", 204)
	form.Del("isbn")
	form.Set("hardcover_book", "12")
	if !post("preview", 200).CatalogOnly {
		t.Fatal("unrelated save rewrites ISBNs")
	}
	post("save", 204)
	b, err := db.Editable(t.Context(), id)
	if err != nil || b.Draft.IDs.ISBN != "0306406152\n9780306406157" {
		t.Fatal(b, err)
	}
	form.Set("isbn", "9780306406157")
	post("preview", 200)
	post("save", 204)
	data, err := root.ReadFile("one.epub")
	if err != nil {
		t.Fatal(err)
	}
	m, err := metadata.Extract(bytes.NewReader(data), int64(len(data)), "EPUB")
	if err != nil || len(m.Identifiers) != 2 || m.Identifiers[1].Value != "9780306406157" {
		t.Fatal(m, err)
	}
}

func TestReconcilePackageISBN(t *testing.T) {
	const number = "0306406152"
	db, root, h, id := editorWithMetadata(t, "3.0", "urn:isbn:"+number, "")
	form := url.Values{"title": {"Old"}, "sort": {"Old"}, "revision": {"0"}}
	post := editPoster(t, h, id, form)
	check := func(want ...string) {
		t.Helper()
		b, err := db.Editable(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		m := embeddedFields(t.Context(), db, root, b)
		if m == nil || !slices.Equal(m.ISBNs, want) {
			t.Fatal(m)
		}
		data, err := root.ReadFile("one.epub")
		if err != nil {
			t.Fatal(err)
		}
		info, err := epub.Inspect(bytes.NewReader(data), int64(len(data)))
		if err != nil || info.Identifier != "urn:isbn:"+number {
			t.Fatal("changed publication identifier", err)
		}
	}
	check()
	post("preview", 200)
	post("save", 204)
	check(number)
	post("preview", 422)
	form.Set("isbn", "")
	post("preview", 200)
	post("save", 204)
	check()
	post("preview", 422)
}

func TestKeepAmbiguousMetadataOnIDSave(t *testing.T) {
	_, root, h, id := editorWithMetadata(t, "3.0", "one", `<dc:title>Other title</dc:title>
 <dc:creator id="second">Second</dc:creator><meta refines="#second" property="display-seq">2</meta>
 <meta property="belongs-to-collection" id="arc">Arc</meta>
 <meta property="collection-type" refines="#arc">series</meta>
 <meta name="calibre:series" content="Different"/>`)
	form := url.Values{"title": {"Old"}, "sort": {"Old"}, "revision": {"0"}, "hardcover_book": {"42"}}
	post := editPoster(t, h, id, form)
	old, err := root.Stat("one.epub")
	if err != nil {
		t.Fatal(err)
	}
	review := post("preview", 200)
	if !review.CatalogOnly || len(review.Warnings) != 3 {
		t.Fatal(review)
	}
	post("save", 204)
	now, err := root.Stat("one.epub")
	if err != nil || !os.SameFile(old, now) {
		t.Fatal("ambiguous file replaced", err)
	}
	form.Set("title", "New")
	post("preview", 422)
}

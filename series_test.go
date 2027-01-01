package main

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/bryanwweber/ebook-manager/internal/library"
	"github.com/bryanwweber/ebook-manager/internal/metadata"
)

func TestSeriesEditor(t *testing.T) {
	for _, version := range []string{"2.0", "3.0"} {
		t.Run(version, func(t *testing.T) {
			db, root, h, id := editorFixture(t, version)
			form := url.Values{"revision": {"0"}, "title": {"Old"}, "sort": {"Old"}}
			post := editPoster(t, h, id, form)
			set := func(entries ...membership) {
				t.Helper()
				data, err := json.Marshal(entries)
				if err != nil {
					t.Fatal(err)
				}
				form.Set("series", string(data))
			}
			for _, bad := range []string{"null", `[{"ID":"0","Name":"Test","Position":1.10}]`, `[{"ID":"01","Name":"Test","Position":""}]`} {
				form.Set("series", bad)
				post("preview", 400)
			}
			arc := membership{groupOption{"0", " The Arc ", "Arc, The", false, 0, ""}, "1.10"}
			next := membership{groupOption{ID: "0", Name: "Next"}, "0"}
			set(arc, next)
			if version == "2.0" {
				post("preview", 422)
				set(arc)
			}
			review := post("preview", 200)
			pos := "1.10"
			if version == "2.0" {
				pos = "1.1"
				if !strings.Contains(strings.Join(review.Warnings, " "), "catalog") {
					t.Fatal(review)
				}
			}
			if review.Series[0].Position != pos || review.Series[0].Name != "The Arc" || review.CatalogOnly {
				t.Fatal(review)
			}
			post("save", 204)
			var matches []groupOption
			w := get(h, "/manage/series?q=Arc%2C+The")
			if err := json.Unmarshal(w.Body.Bytes(), &matches); err != nil || len(matches) != 1 || matches[0].Example != "Old" || matches[0].Count != 1 {
				t.Fatal(matches, err)
			}
			arc = membership{matches[0], pos}
			arc.Sort, arc.Rename = "Different", true
			before, err := root.ReadFile("one.epub")
			if err != nil {
				t.Fatal(err)
			}
			if version == "3.0" {
				if _, err = db.Exec("UPDATE book_series SET position_text=NULL"); err != nil {
					t.Fatal(err)
				}
				arc.Position = "1.1"
				b, err := db.Editable(t.Context(), id)
				if err != nil {
					t.Fatal(err)
				}
				next = memberships(b.Draft.Series, b.SeriesUses)[1]
				next.Position = ""
				set(next, arc)
			} else {
				set(arc)
			}
			review = post("preview", 200)
			if review.CatalogOnly != (version == "2.0") || review.Series[len(review.Series)-1].Position != pos {
				t.Fatal(review)
			}
			post("save", 204)
			after, err := root.ReadFile("one.epub")
			if err != nil || bytes.Equal(before, after) != review.CatalogOnly {
				t.Fatal("unexpected replacement", err)
			}
			form.Del("series")
			form.Set("title", "Later")
			post("preview", 200)
			post("save", 204)
			b, err := db.Editable(t.Context(), id)
			if err != nil || len(b.Draft.Series) != len(review.Series) || b.Draft.Series[0].Position != pos || b.Draft.Series[0].Sort != "Different" {
				t.Fatal(b, err)
			}
			f, err := root.Open("one.epub")
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			m, err := metadata.Extract(f, b.File.Size, "EPUB")
			if err != nil || len(m.Series) != len(review.Series) || m.Series[0].PositionText != pos || m.Series[0].Name != "The Arc" {
				t.Fatal(m, err)
			}
			if version == "3.0" && (m.Series[1].Position != nil || m.Series[0].Sort != "Different") {
				t.Fatal(m.Series)
			}
			// Another import shares the reviewed identity before Save.
			arc.Name, arc.Position = "Renamed", pos
			set(arc)
			post("preview", 200)
			zero := 0.0
			for i, position := range []*float64{&zero, nil} {
				other := metadata.Metadata{Title: []string{"Zero", "Unnumbered"}[i], Series: []metadata.Series{{SortableName: metadata.SortableName{Name: "The Arc"}, Position: position}}}
				if err := db.AddBook(t.Context(), other, library.File{Format: "PDF", Path: other.Title + ".pdf", Size: 1}, fmt.Sprintf("%064x", i+1)); err != nil {
					t.Fatal(err)
				}
			}
			post("save", 409)
			var listing feed
			w = get(h, "/opds/series/"+arc.ID)
			if err := xml.Unmarshal(w.Body.Bytes(), &listing); err != nil || len(listing.Entries) != 3 ||
				listing.Entries[0].Title != "Zero" || listing.Entries[1].Title != "Later" || listing.Entries[2].Title != "Unnumbered" {
				t.Fatal(listing, err)
			}
			form.Set("series", "[]")
			post("preview", 200)
			post("save", 204)
			b, err = db.Editable(t.Context(), id)
			if err != nil || len(b.Draft.Series) != 0 {
				t.Fatal(b, err)
			}
		})
	}
}

func editPoster(t *testing.T, h http.Handler, id string, form url.Values) func(string, int) editReview {
	return func(action string, want int) editReview {
		t.Helper()
		r := httptest.NewRequest("POST", "/manage/books/"+id+"/"+action, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("X-Editor", "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s: got %d %s, want %d", action, w.Code, w.Body.String(), want)
		}
		var review editReview
		if want == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), &review); err != nil {
				t.Fatal(err)
			}
			form.Set("review", review.Review)
		}
		if want == 204 {
			n, _ := strconv.Atoi(form.Get("revision"))
			form.Set("revision", strconv.Itoa(n+1))
		}
		return review
	}
}

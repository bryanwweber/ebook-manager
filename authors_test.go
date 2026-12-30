package main

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/bryanwweber/ebook-manager/internal/library"
	"github.com/bryanwweber/ebook-manager/internal/metadata"
)

func TestAuthorEditor(t *testing.T) {
	for _, version := range []string{"2.0", "3.0"} {
		t.Run(version, func(t *testing.T) {
			db, root, h, id := editorFixture(t, version)
			ctx := t.Context()
			other := metadata.Metadata{Title: "Other", Authors: []metadata.SortableName{{Name: "Grace Hopper", Sort: "Hopper, Grace"}}}
			add := func(n int) {
				t.Helper()
				if err := db.AddBook(ctx, other, library.File{Format: "PDF", Path: fmt.Sprintf("%d.pdf", n), Size: 1}, fmt.Sprintf("%064x", n)); err != nil {
					t.Fatal(err)
				}
			}
			add(1)
			var matches []authorCredit
			result := get(h, "/manage/authors?q=hopper")
			if err := json.Unmarshal(result.Body.Bytes(), &matches); err != nil || len(matches) != 1 || matches[0].Example != "Other" || matches[0].Count != 1 {
				t.Fatal(result.Body.String(), err)
			}
			b, err := db.Editable(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			ada := credits(b.Draft.Authors, b.AuthorUses)[0]
			ada.Rename = true
			ada.Name, ada.Sort = "Ada Lovelace", "Lovelace, Ada"
			grace := matches[0]
			newAuthor := authorCredit{ID: "0", Name: " Grace  Hopper ", Sort: "Different"}
			form := url.Values{"revision": {"0"}, "title": {"Old"}, "sort": {"Old"}}
			post := func(action string, want int, authors ...authorCredit) editReview {
				t.Helper()
				raw, err := json.Marshal(authors)
				if err != nil {
					t.Fatal(err)
				}
				form.Set("credits", string(raw))
				r := httptest.NewRequest("POST", "/manage/books/"+id+"/"+action, strings.NewReader(form.Encode()))
				r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				r.Header.Set("X-Editor", "1")
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				if w.Code != want {
					t.Fatalf("%s got %d %q, want %d", action, w.Code, w.Body.String(), want)
				}
				var review editReview
				if want == 200 {
					if err = json.Unmarshal(w.Body.Bytes(), &review); err != nil {
						t.Fatal(err)
					}
					form.Set("review", review.Review)
				}
				return review
			}
			post("preview", 400)
			post("preview", 400, authorCredit{Name: "Missing ID"})
			post("preview", 422, grace, grace)
			post("preview", 422, grace, authorCredit{ID: "0", Name: grace.Name})
			if p := post("preview", 200, newAuthor); len(p.Warnings) != 2 {
				t.Fatal(p)
			}
			post("preview", 200, grace, ada)
			post("save", 409, ada, grace)
			// A second book starts using Ada after the review. Do not rename that group.
			other.Authors = []metadata.SortableName{{Name: "Ada"}}
			add(2)
			post("save", 409, grace, ada)
			ada.ID, ada.Rename = "0", false
			p := post("preview", 200, grace, ada)
			if len(p.Authors) != 2 || p.Authors[0].ID != grace.ID || p.Authors[1].ID != "0" {
				t.Fatal(p)
			}
			post("save", 204, grace, ada)
			b, err = db.Editable(ctx, id)
			if err != nil || len(b.Draft.Authors) != 2 || b.AuthorUses[b.Draft.Authors[0].ID] != 2 {
				t.Fatal(b, err)
			}
			file, _, err := db.OpenDownload(ctx, root, b.File.ID)
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			m, err := metadata.Extract(file, b.File.Size, "EPUB")
			if err != nil || len(m.Authors) != 2 || m.Authors[0].Sort != grace.Sort || m.Authors[1].Name != ada.Name || m.Authors[1].Sort != ada.Sort {
				t.Fatal(m, err)
			}
			form.Set("revision", "1")
			order := credits(b.Draft.Authors, b.AuthorUses)
			post("preview", 200, order[1], order[0])
			post("save", 204, order[1], order[0])
			form.Set("revision", "2")
			post("preview", 200, []authorCredit{}...)
			post("save", 204, []authorCredit{}...)
			b, err = db.Editable(ctx, id)
			if err != nil || len(b.Draft.Authors) != 0 {
				t.Fatal(b, err)
			}
		})
	}
}

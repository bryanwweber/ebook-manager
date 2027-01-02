package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/bryanwweber/ebook-manager/internal/library"
)

type fixtureTransport func(*http.Request) (*http.Response, error)

func (f fixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

const workFixture = `{"id":42,"title":"An Example","contributions":[{"author":{"name":"Ada"},"contributor_role":{"name":"Author"}}],"book_series":[{"series":{"name":"Arc"},"details":"1.10","position":1.1},{"series":{"name":"Other"},"position":0}]}`
const editionFixture = `{"data":{"edition":{"id":17,"title":"Example edition","book":` + workFixture + `,"isbn_13":"9780306406157","reading_format":{"format":"Ebook"},"language":{"language":"English"},"publisher":{"name":"Press"},"release_date":"2025-01-01"}}}`

func response(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}
}
func TestHardcoverQueries(t *testing.T) {
	for _, tc := range []struct {
		work, edition string
		wantID        int
		query, body   string
	}{
		{"42", "", 42, bookQuery, `{"data":{"book":` + workFixture + `}}`},
		{"", "17", 17, editionQuery, editionFixture},
		{"42", "17", 17, editionQuery, editionFixture},
	} {
		client := newHardcoverClient("Bearer fixture")
		calls := 0
		client.http.Transport = fixtureTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			var req struct {
				Query     string
				Variables map[string]int
			}
			if r.URL.String() != "https://api.hardcover.app/v1/graphql" || r.Method != "POST" || r.Header.Get("Authorization") != "Bearer fixture" || json.NewDecoder(r.Body).Decode(&req) != nil || req.Query != tc.query || len(req.Variables) != 1 || req.Variables["id"] != tc.wantID {
				t.Fatal("unexpected request", req)
			}
			return response(200, tc.body), nil
		})
		b, e, err := client.lookup(t.Context(), library.BookIDs{HardcoverBook: tc.work, HardcoverEdition: tc.edition, ISBN: "local only"})
		if err != nil || calls != 1 || b.ID != 42 || b.Contributions[0].Role.Name != "Author" || b.Series[0].Details != "1.10" || b.Series[1].Position.String() != "0" {
			t.Fatal(b, err)
		}
		if (e == nil) != (tc.edition == "") || e != nil && (e.ID != 17 || e.Publisher.Name != "Press" || e.Reading.Format != "Ebook") {
			t.Fatal(e)
		}
	}
}

func TestHardcoverFailures(t *testing.T) {
	for _, tc := range []struct {
		status        int
		body, message string
	}{
		{200, editionFixture, "different book"},
		{200, `{"data":{"edition":null}}`, "could not find"},
		{200, `{"data":{"edition":{"id":17}}}`, "could not return"},
		{200, `{"data":{"edition":null},"errors":[{"message":"secret"}]}`, "could not return"},
		{200, `broken`, "could not return"},
		{401, "secret", "denied"}, {403, "secret", "denied"}, {429, "secret", "rate limit"}, {503, "secret", "could not return"},
		{0, "", "timed out"},
	} {
		client := newHardcoverClient("fixture")
		client.http.Transport = fixtureTransport(func(r *http.Request) (*http.Response, error) {
			if tc.status == 0 {
				return nil, context.DeadlineExceeded
			}
			return response(tc.status, tc.body), nil
		})
		b, e, err := client.lookup(t.Context(), library.BookIDs{HardcoverBook: "43", HardcoverEdition: "17"})
		if err == nil || !strings.Contains(err.Error(), tc.message) || strings.Contains(err.Error(), "secret") || b != nil || e != nil {
			t.Fatal(tc.status, err)
		}
	}
}

func TestHardcoverHandler(t *testing.T) {
	t.Setenv("EBOOK_HARDCOVER_TOKEN", "")
	db, root, routes, id := editorWithMetadata(t, "3.0", "one", "")
	path := "/manage/books/" + id + "/hardcover"
	post := func(h http.Handler, revision string, want int) string {
		t.Helper()
		r := httptest.NewRequest("POST", path, nil)
		r.SetPathValue("id", id)
		r.Header.Set("X-Editor", "1")
		r.Header.Set("X-Revision", revision)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("got %d, want %d: %s", w.Code, want, w.Body)
		}
		return w.Body.String()
	}
	post(routes, "0", 503)
	c := newHardcoverClient("fixture")
	calls := 0
	c.http.Transport = fixtureTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if calls == 2 {
			if _, err := db.Exec("UPDATE books SET metadata_revision=metadata_revision+1 WHERE id=?", id); err != nil {
				t.Fatal(err)
			}
		}
		return response(200, editionFixture), nil
	})
	h := c.handler(db, root)
	post(h, "0", 422)
	if _, err := db.Exec("INSERT INTO identifiers VALUES (?,'hardcover_edition','17')", id); err != nil {
		t.Fatal(err)
	}
	post(h, "1", 409)
	if calls != 0 {
		t.Fatal("requested without current saved ID")
	}
	if _, err := db.Exec("UPDATE books SET title='Catalog spelling',title_sort='Filing order' WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	before, err := db.Editable(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	body := post(h, "0", 200)
	if !strings.Contains(body, "Example edition") || !strings.Contains(body, "An Example") {
		t.Fatal(body)
	}
	var data struct {
		Catalog, Embedded comparisonFields
		CandidateISBNs    []string
	}
	if err := json.Unmarshal([]byte(body), &data); err != nil || data.Catalog.Title != "Catalog spelling" || data.Catalog.TitleSort != "Filing order" || data.Embedded.TitleSort != "" || data.Embedded.Title != "Old" || len(data.Embedded.Authors) != 1 || data.Embedded.Authors[0].Name != "Ada" || len(data.CandidateISBNs) != 1 || strings.Contains(body, "one.epub") {
		t.Fatal(body, err)
	}
	after, err := db.Editable(t.Context(), id)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("lookup modified catalog", err)
	}
	post(h, "0", 409)
}

func TestEditionISBNs(t *testing.T) {
	e := &hardcoverEdition{ISBN13: "9780306406157", ISBN10: "0306406151"}
	for _, format := range []string{"", "Paperback", "Audio", "PDF", "EPUB", "Ebook"} {
		e.Reading.Format = format
		got := e.candidateISBNs()
		if format == "EPUB" || format == "Ebook" {
			if len(got) != 1 || got[0] != e.ISBN13 {
				t.Fatal(format, got)
			}
		} else if len(got) != 0 {
			t.Fatal(format, got)
		}
	}
	e.Physical = "Hardcover"
	if got := e.candidateISBNs(); len(got) != 0 {
		t.Fatal(got)
	}
}

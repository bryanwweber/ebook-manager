package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/bryanwweber/ebook-manager/internal/library"
)

// Only the saved numeric ID goes into the GraphQL variables. An edition
// includes its parent, so checking a pair never requires a second request.
const creditsQuery = `contributions { author { name } contribution contributor_role { name } }`
const bookFields = `id title subtitle ` + creditsQuery + `
 book_series { series { name } details position compilation }`
const bookQuery = `query Work($id: Int!) { book: books_by_pk(id: $id) { ` + bookFields + ` } }`
const editionQuery = `query Edition($id: Int!) { edition: editions_by_pk(id: $id) {
 id title subtitle isbn_10 isbn_13 release_date physical_format edition_format
 reading_format { format } language { language } publisher { name }
 ` + creditsQuery + `
 book { ` + bookFields + ` }
} }`

type hardcoverCredit struct {
	Author       struct{ Name string }
	Contribution string
	Role         struct{ Name string } `json:"contributor_role"`
}
type hardcoverBook struct {
	ID              int
	Title, Subtitle string
	Contributions   []hardcoverCredit
	Series          []struct {
		Series      struct{ Name string }
		Details     string
		Position    *json.Number
		Compilation bool
	} `json:"book_series"`
}
type hardcoverEdition struct {
	ID              int
	Title, Subtitle string
	ISBN10          string                  `json:"isbn_10"`
	ISBN13          string                  `json:"isbn_13"`
	Date            string                  `json:"release_date"`
	Physical        string                  `json:"physical_format"`
	Format          string                  `json:"edition_format"`
	Reading         struct{ Format string } `json:"reading_format"`
	Language        struct{ Language string }
	Publisher       struct{ Name string }
	Contributions   []hardcoverCredit
	Book            *hardcoverBook
}

type hardcoverClient struct {
	token string
	http  *http.Client
}

func newHardcoverClient(token string) hardcoverClient {
	token = strings.TrimSpace(token)
	if len(token) >= 7 && strings.EqualFold(token[:7], "Bearer ") {
		token = strings.TrimSpace(token[7:])
	}
	return hardcoverClient{token: token, http: &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

var (
	errUnavailable = errors.New("Hardcover could not return this record. Try again later.")
	errMissing     = errors.New("Hardcover could not find this record. Check the saved ID.")
	errPair        = errors.New("This Hardcover edition belongs to a different book. Check the saved IDs.")
	errIDs         = errors.New("Save a valid Hardcover book or edition ID first.")
	errTimeout     = errors.New("Hardcover timed out. Try again later.")
)

func hardcoverID(s string) (uint64, bool) {
	if s == "" {
		return 0, true
	}
	id, err := strconv.ParseUint(s, 10, 31)
	return id, err == nil && id > 0
}

// Only return selected catalog fields and local error messages to the browser.
func (c hardcoverClient) lookup(ctx context.Context, ids library.BookIDs) (*hardcoverBook, *hardcoverEdition, error) {
	bookID, bookOK := hardcoverID(ids.HardcoverBook)
	editionID, editionOK := hardcoverID(ids.HardcoverEdition)
	if !bookOK || !editionOK {
		return nil, nil, errIDs
	}
	query, id := bookQuery, bookID
	if editionID != 0 {
		query, id = editionQuery, editionID
	}
	if id == 0 {
		return nil, nil, errIDs
	}
	body, _ := json.Marshal(map[string]any{"query": query, "variables": map[string]uint64{"id": id}})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.hardcover.app/v1/graphql", bytes.NewReader(body))
	if err != nil {
		return nil, nil, errUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "ebook-manager (manual metadata lookup)")
	res, err := c.http.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, nil, errTimeout
		}
		return nil, nil, errUnavailable
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, nil, errors.New("Hardcover denied access. Check the server token, its expiry and catalog permissions.")
	case http.StatusTooManyRequests:
		return nil, nil, errors.New("Hardcover rate limit reached. Try again later.")
	case http.StatusOK:
	default:
		return nil, nil, errUnavailable
	}
	var result struct {
		Data *struct {
			Book    *hardcoverBook
			Edition *hardcoverEdition
		}
		Errors []json.RawMessage
	}
	const limit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if errors.Is(err, context.DeadlineExceeded) {
		return nil, nil, errTimeout
	}
	if err != nil || len(data) > limit || json.Unmarshal(data, &result) != nil || len(result.Errors) > 0 || result.Data == nil {
		return nil, nil, errUnavailable
	}
	book := result.Data.Book
	var edition *hardcoverEdition
	if editionID != 0 {
		edition = result.Data.Edition
		if edition == nil {
			return nil, nil, errMissing
		}
		if edition.ID <= 0 || uint64(edition.ID) != editionID || edition.Book == nil {
			return nil, nil, errUnavailable
		}
		book = edition.Book
	}
	if book == nil {
		return nil, nil, errMissing
	}
	if book.ID <= 0 {
		return nil, nil, errUnavailable
	}
	if bookID != 0 && uint64(book.ID) != bookID {
		if edition != nil {
			return nil, nil, errPair
		}
		return nil, nil, errUnavailable
	}
	return book, edition, nil
}

// Recheck the saved revision after the network call. An editor in another
// tab can change the match while this request is waiting for Hardcover.
func (c hardcoverClient) handler(db *library.DB, root *os.Root) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Editor") != "1" {
			http.Error(w, "Use the library editor.", http.StatusForbidden)
			return
		}
		if c.token == "" {
			http.Error(w, "Hardcover lookup is not configured.", http.StatusServiceUnavailable)
			return
		}
		id := r.PathValue("id")
		revision, err := strconv.ParseInt(r.Header.Get("X-Revision"), 10, 64)
		if err != nil {
			http.Error(w, "Invalid book revision.", http.StatusBadRequest)
			return
		}
		current := func() (library.EditableBook, bool) {
			b, err := db.Editable(r.Context(), id)
			if err != nil {
				http.Error(w, "Cannot load this book.", http.StatusNotFound)
				return b, false
			}
			if b.Draft.Revision != revision {
				http.Error(w, "The saved book changed. Check the current book before looking it up again.", http.StatusConflict)
				return b, false
			}
			return b, true
		}
		saved, ok := current()
		if !ok {
			return
		}
		book, edition, err := c.lookup(r.Context(), saved.Draft.IDs)
		if err != nil {
			status := http.StatusBadGateway
			switch err {
			case errIDs, errPair, errMissing:
				status = http.StatusUnprocessableEntity
			case errTimeout:
				status = http.StatusGatewayTimeout
			}
			http.Error(w, err.Error(), status)
			return
		}
		embedded := embeddedFields(r.Context(), db, root, saved)
		if _, ok := current(); !ok {
			return
		}
		if edition != nil {
			edition.Book = nil
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(struct {
			Book           *hardcoverBook
			Edition        *hardcoverEdition
			Catalog        comparisonFields
			Embedded       *comparisonFields
			CandidateISBNs []string
		}{book, edition, catalogFields(saved.Draft), embedded, edition.candidateISBNs()})
	}
}

package main

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/bryanwweber/ebook-manager/internal/library"
)

// Use decimal strings so even large SQLite identities survive a browser round trip.
type authorCredit struct {
	ID, Name, Sort string
	Rename         bool
	Count          int
	Example        string `json:",omitempty"`
}

func credits(authors []library.Selection, uses map[int64]int) []authorCredit {
	out := make([]authorCredit, len(authors))
	for i, a := range authors {
		out[i] = authorCredit{ID: strconv.FormatInt(a.ID, 10), Name: a.Name, Sort: a.Sort, Rename: a.Rename, Count: uses[a.ID]}
	}
	return out
}

func (p editorPage) AuthorJSON() (string, error) {
	data, err := json.Marshal(credits(p.Book.Draft.Authors, p.Book.AuthorUses))
	return string(data), err
}

func readCredits(values []string) ([]library.Selection, bool) {
	var submitted []authorCredit
	if len(values) != 1 || json.Unmarshal([]byte(values[0]), &submitted) != nil || submitted == nil {
		return nil, false
	}
	// An explicit empty array clears the credits. Never infer removal from an
	// omitted field or trust client-supplied usage counts.
	authors := make([]library.Selection, len(submitted))
	for i, c := range submitted {
		id, err := strconv.ParseInt(c.ID, 10, 64)
		if err != nil || id < 0 || strconv.FormatInt(id, 10) != c.ID {
			return nil, false
		}
		authors[i].ID, authors[i].Name, authors[i].Sort, authors[i].Rename = id, c.Name, c.Sort, c.Rename
	}
	return authors, true
}

func authorSuggestions(db *library.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		list, err := db.Suggestions(r.Context(), "authors", r.URL.Query().Get("q"))
		if err != nil {
			http.Error(w, "Could not look up authors.", http.StatusInternalServerError)
			return
		}
		out := make([]authorCredit, len(list))
		for i, a := range list {
			out[i] = authorCredit{ID: strconv.FormatInt(a.ID, 10), Name: a.Name, Sort: a.Sort, Count: a.Count, Example: a.Example}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(out)
	}
}

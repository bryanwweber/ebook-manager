package main

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/bryanwweber/ebook-manager/internal/library"
)

// Use decimal strings so even large SQLite identities survive a browser round trip.
type groupOption struct {
	ID, Name, Sort string
	Rename         bool
	Count          int
	Example        string `json:",omitempty"`
}

func credits(authors []library.Selection, uses map[int64]int) []groupOption {
	out := make([]groupOption, len(authors))
	for i, a := range authors {
		out[i] = groupOption{ID: strconv.FormatInt(a.ID, 10), Name: a.Name, Sort: a.Sort, Rename: a.Rename, Count: uses[a.ID]}
	}
	return out
}

func (p editorPage) AuthorJSON() (string, error) {
	data, err := json.Marshal(credits(p.Book.Draft.Authors, p.Book.AuthorUses))
	return string(data), err
}

func readCredits(values []string) ([]library.Selection, bool) {
	var submitted []groupOption
	if len(values) != 1 || json.Unmarshal([]byte(values[0]), &submitted) != nil || submitted == nil {
		return nil, false
	}
	// An explicit empty array clears the credits. Never infer removal from an
	// omitted field or trust client-supplied usage counts.
	authors := make([]library.Selection, len(submitted))
	for i, c := range submitted {
		var ok bool
		authors[i], ok = c.selection()
		if !ok {
			return nil, false
		}
	}
	return authors, true
}

func groupSuggestions(db *library.DB, kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		list, err := db.Suggestions(r.Context(), kind, r.URL.Query().Get("q"))
		if err != nil {
			http.Error(w, "Could not look up "+kind+".", http.StatusInternalServerError)
			return
		}
		out := make([]groupOption, len(list))
		for i, a := range list {
			out[i] = groupOption{ID: strconv.FormatInt(a.ID, 10), Name: a.Name, Sort: a.Sort, Count: a.Count, Example: a.Example}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}
}

func (c groupOption) selection() (library.Selection, bool) {
	id, err := strconv.ParseInt(c.ID, 10, 64)
	if err != nil || id < 0 || strconv.FormatInt(id, 10) != c.ID {
		return library.Selection{}, false
	}
	var g library.Selection
	g.ID, g.Name, g.Sort, g.Rename = id, c.Name, c.Sort, c.Rename
	return g, true
}

type membership struct {
	groupOption
	Position string
}

func memberships(series []library.SeriesSelection, uses map[int64]int) []membership {
	out := make([]membership, len(series))
	for i, s := range series {
		out[i] = membership{groupOption{ID: strconv.FormatInt(s.ID, 10), Name: s.Name, Sort: s.Sort, Rename: s.Rename, Count: uses[s.ID]}, s.Position}
	}
	return out
}

func (p editorPage) SeriesJSON() (string, error) {
	data, err := json.Marshal(memberships(p.Book.Draft.Series, p.Book.SeriesUses))
	return string(data), err
}

func readSeries(values []string) ([]library.SeriesSelection, bool) {
	var submitted []struct {
		groupOption
		Position *string
	}
	if len(values) != 1 || json.Unmarshal([]byte(values[0]), &submitted) != nil || submitted == nil {
		return nil, false
	}
	series := make([]library.SeriesSelection, len(submitted))
	for i, s := range submitted {
		g, ok := s.selection()
		if !ok || s.Position == nil {
			return nil, false
		}
		series[i] = library.SeriesSelection{Selection: g, Position: *s.Position}
	}
	return series, true
}

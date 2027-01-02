package main

import (
	"bytes"
	"database/sql"
	_ "embed"
	"errors"
	"html/template"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
	"uuid"

	"github.com/bryanwweber/ebook-manager/internal/library"
	"golang.org/x/text/unicode/norm"
)

//go:embed editor/library.html
var editorHTML string

//go:embed editor/library.css
var editorCSS []byte

//go:embed editor/theme.js
var editorThemeJS []byte

//go:embed editor/edit.js
var editorEditJS []byte

//go:embed editor/hardcover.js
var editorHardcoverJS []byte

//go:embed editor/groups.js
var editorGroupsJS []byte

type editorPage struct {
	HardcoverEnabled            bool
	Query, Letter               string
	Letters                     []string
	Page, Previous, Next, Total int
	Books                       []library.Book
	Book                        *library.EditableBook
}

func editorHandler(db *library.DB, root *os.Root) http.Handler {
	hardcover := newHardcoverClient(os.Getenv("EBOOK_HARDCOVER_TOKEN"))
	view := template.Must(template.New("library").Parse(editorHTML))
	mux := http.NewServeMux()
	mux.HandleFunc("GET /manage/edit.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		_, _ = w.Write(editorEditJS)
	})
	mux.HandleFunc("GET /manage/hardcover.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		_, _ = w.Write(editorHardcoverJS)
	})
	mux.HandleFunc("GET /manage/groups.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		_, _ = w.Write(editorGroupsJS)
	})
	mux.HandleFunc("GET /manage/authors", groupSuggestions(db, "authors"))
	mux.HandleFunc("GET /manage/series", groupSuggestions(db, "series"))
	protect := http.NewCrossOriginProtection()
	mux.Handle("POST /manage/books/{id}/hardcover", protect.Handler(hardcover.handler(db, root)))
	mux.Handle("POST /manage/books/{id}/preview", protect.Handler(editHandler(db, root, false)))
	mux.Handle("POST /manage/books/{id}/save", protect.Handler(editHandler(db, root, true)))
	mux.HandleFunc("GET /manage/covers/{id}", coverHandler(db))
	mux.HandleFunc("GET /manage/library.css", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		_, _ = w.Write(editorCSS)
	})
	mux.HandleFunc("GET /manage/theme.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		_, _ = w.Write(editorThemeJS)
	})
	show := func(w http.ResponseWriter, r *http.Request) {
		data, err := loadEditorPage(db, r)
		data.HardcoverEnabled = hardcover.token != ""
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		var body bytes.Buffer
		if err != nil || view.Execute(&body, data) != nil {
			http.Error(w, "Cannot load catalog", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(body.Bytes())
	}
	mux.HandleFunc("GET /manage/{$}", show)
	mux.HandleFunc("GET /manage/books/{id}", show)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A proxy may protect the literal prefix before Go unescapes it.
		if !strings.HasPrefix(r.URL.EscapedPath(), "/manage/") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		mux.ServeHTTP(w, r)
	})
}

func loadEditorPage(db *library.DB, r *http.Request) (editorPage, error) {
	const pageSize = 25
	query := r.URL.Query()
	p := editorPage{Page: 1, Query: strings.TrimSpace(query.Get("q"))}
	p.Letter = query.Get("letter")
	if p.Letter != "" && p.Letter != titleLetter(p.Letter) {
		return p, sql.ErrNoRows
	}
	if raw := query.Get("page"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			return p, sql.ErrNoRows
		}
		p.Page = n
	}
	if id := r.PathValue("id"); id != "" {
		if _, err := uuid.Parse(id); err != nil {
			return p, sql.ErrNoRows
		}
		book, err := db.Editable(r.Context(), id)
		p.Book = &book
		return p, err
	}
	books, err := db.Browse(r.Context(), "search", 0, p.Query)
	if err != nil {
		return p, err
	}
	// Build the index from all matching EPUBs before filtering or paging.
	available := make(map[string]bool)
	filtered := books[:0]
	for _, b := range books {
		if !slices.ContainsFunc(b.Files, func(f library.File) bool { return f.Format == "EPUB" }) {
			continue
		}
		letter := titleLetter(b.Sort)
		available[letter] = true
		if p.Letter == "" || p.Letter == letter {
			filtered = append(filtered, b)
		}
	}
	books = filtered
	for key := range available {
		p.Letters = append(p.Letters, key)
	}
	slices.Sort(p.Letters)
	p.Total = len(books)
	if p.Page > 1 {
		if p.Page > (p.Total+pageSize-1)/pageSize {
			return p, sql.ErrNoRows
		}
		p.Previous = p.Page - 1
	}
	start := (p.Page - 1) * pageSize
	end := min(start+pageSize, p.Total)
	p.Books = books[start:end]
	if end < p.Total {
		p.Next = p.Page + 1
	}
	return p, nil
}

// Browse supplies the catalog's case-folded sort title. Group accented Latin
// letters with their base letter and keep other scripts accessible.
func titleLetter(title string) string {
	r, _ := utf8.DecodeRuneInString(strings.TrimSpace(title))
	if !unicode.IsLetter(r) {
		return "#"
	}
	if unicode.Is(unicode.Latin, r) {
		r, _ = utf8.DecodeRuneInString(norm.NFD.String(string(r)))
	}
	return string(unicode.ToUpper(r))
}

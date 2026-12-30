package main

import (
	"bytes"
	"database/sql"
	_ "embed"
	"errors"
	"html/template"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"uuid"

	"github.com/bryanwweber/ebook-manager/internal/library"
)

//go:embed editor/library.html
var editorHTML string

//go:embed editor/library.css
var editorCSS []byte

//go:embed editor/theme.js
var editorThemeJS []byte

//go:embed editor/status.js
var editorStatusJS []byte

type editorPage struct {
	Query                       string
	Page, Previous, Next, Total int
	Books                       []library.Book
	Book                        *library.EditableBook
	Importing                   bool
}

func editorHandler(db *library.DB) http.Handler {
	view := template.Must(template.New("library").Parse(editorHTML))
	mux := http.NewServeMux()
	mux.HandleFunc("GET /manage/covers/{id}", coverHandler(db))
	mux.HandleFunc("GET /manage/library.css", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Write(editorCSS)
	})
	mux.HandleFunc("GET /manage/theme.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Write(editorThemeJS)
	})
	mux.HandleFunc("GET /manage/status.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Write(editorStatusJS)
	})
	mux.HandleFunc("GET /manage/importing", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(strconv.FormatBool(db.Importing())))
	})
	show := func(w http.ResponseWriter, r *http.Request) {
		data, err := loadEditorPage(db, r)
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
		w.Write(body.Bytes())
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
	p := editorPage{Page: 1, Query: strings.TrimSpace(query.Get("q")), Importing: db.Importing()}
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
	books = slices.DeleteFunc(books, func(b library.Book) bool {
		return !slices.ContainsFunc(b.Files, func(f library.File) bool { return f.Format == "EPUB" })
	})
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

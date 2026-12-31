package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"uuid"

	"github.com/bryanwweber/ebook-manager/internal/epub"
	"github.com/bryanwweber/ebook-manager/internal/library"
)

type editReview struct {
	Title, Sort, Version, Review string
	Authors                      []authorCredit
	Warnings                     []string
}

type currentEdit struct {
	Title, Sort, Revision string
	Authors               []authorCredit
}

func editHandler(db *library.DB, root *os.Root, save bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Require a header that a cross-origin HTML form cannot supply.
		if r.Header.Get("X-Editor") != "1" {
			http.Error(w, "Use the library editor.", http.StatusForbidden)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		if r.ParseForm() != nil {
			http.Error(w, "Invalid or oversized form.", http.StatusBadRequest)
			return
		}
		id := r.PathValue("id")
		revision, err := strconv.ParseInt(r.PostForm.Get("revision"), 10, 64)
		_, badID := uuid.Parse(id)
		if err != nil || badID != nil || len(r.PostForm["title"]) != 1 || len(r.PostForm["sort"]) != 1 {
			http.Error(w, "Invalid metadata form.", http.StatusBadRequest)
			return
		}

		ctx := r.Context()
		load := func() (library.EditableBook, bool) {
			b, err := db.Editable(ctx, id)
			if err != nil {
				http.Error(w, "Cannot load this book.", http.StatusNotFound)
				return b, false
			}
			// A committed revision may still be waiting for the EPUB rename.
			if b.PublicationPending {
				http.Error(w, "EPUB replacement pending. If this persists, restart the service for recovery.", http.StatusServiceUnavailable)
				return b, false
			}
			return b, true
		}
		conflict := func() {
			if b, ok := load(); ok {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusConflict)
				json.NewEncoder(w).Encode(currentEdit{b.Draft.Title, b.Draft.TitleSort, strconv.FormatInt(b.Draft.Revision, 10), credits(b.Draft.Authors, b.AuthorUses)})
			}
		}
		b, ok := load()
		if !ok {
			return
		}
		if revision != b.Draft.Revision {
			conflict()
			return
		}
		src, file, err := db.OpenDownload(ctx, root, b.File.ID)
		if err != nil {
			http.Error(w, "This EPUB is unavailable. Check the library before editing.", http.StatusServiceUnavailable)
			return
		}
		info, err := epub.Inspect(src, file.File.Size)
		src.Close()
		if file.SHA256 != b.SHA256 {
			conflict()
			return
		}
		if err != nil {
			http.Error(w, "This EPUB cannot be edited safely.", http.StatusUnprocessableEntity)
			return
		}
		d := b.Draft
		d.Title, d.TitleSort = r.PostForm.Get("title"), r.PostForm.Get("sort")
		if raw, present := r.PostForm["credits"]; present {
			d.Authors, ok = readCredits(raw)
			if !ok {
				http.Error(w, "Invalid author list.", http.StatusBadRequest)
				return
			}
		}
		p, err := db.PreviewEdit(ctx, id, d, info.Version)
		var field *library.FieldError
		switch {
		case errors.Is(err, library.ErrEditConflict):
			conflict()
			return
		case errors.As(err, &field):
			http.Error(w, field.Error(), http.StatusUnprocessableEntity)
			return
		case err != nil:
			http.Error(w, "Cannot review this edit.", http.StatusInternalServerError)
			return
		case len(p.Changed) == 0:
			http.Error(w, "No changes to review.", http.StatusUnprocessableEntity)
			return
		}

		// Bind confirmation to the entire normalized snapshot without retaining
		// drafts on the server or exposing file paths to the browser.
		data, err := json.Marshal(p)
		if err != nil {
			http.Error(w, "Cannot prepare review.", http.StatusInternalServerError)
			return
		}
		review := fmt.Sprintf("%x", sha256.Sum256(data))
		if !save {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(editReview{p.After.Title, p.After.TitleSort, info.Version, review, credits(p.After.Authors, p.Before.AuthorUses), p.Warnings})
			return
		}
		if r.PostForm.Get("review") != review {
			conflict()
			return
		}
		err = db.TrySaveEPUB(ctx, root, p)
		switch {
		case err == nil:
			w.WriteHeader(http.StatusNoContent)
		case errors.Is(err, library.ErrWriterBusy):
			http.Error(w, "Library busy. Keep editing and try saving again when available.", http.StatusLocked)
		case errors.Is(err, library.ErrPublicationPending):
			http.Error(w, "Publication needs recovery. Restart the service and check this book before editing.", http.StatusServiceUnavailable)
		case errors.Is(err, library.ErrEditConflict):
			conflict()
		default:
			http.Error(w, "Could not confirm the save. Check this book before trying again.", http.StatusInternalServerError)
		}
	}
}

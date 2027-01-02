package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"uuid"

	"github.com/bryanwweber/ebook-manager/internal/epub"
	"github.com/bryanwweber/ebook-manager/internal/library"
)

type editReview struct {
	IDs                          library.BookIDs
	Title, Sort, Version, Review string
	Authors                      []groupOption
	Series                       []membership
	CatalogOnly                  bool
	Warnings                     []string
}

type currentEdit struct {
	IDs                   library.BookIDs
	Title, Sort, Revision string
	Authors               []groupOption
	Series                []membership
}

func editHandler(db *library.DB, root *os.Root, save bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// CrossOriginProtection permits requests without Origin or Sec-Fetch-Site.
		// Also require a header that an ordinary HTML form cannot supply.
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
			return b, true
		}
		conflict := func() {
			if b, ok := load(); ok {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(currentEdit{b.Draft.IDs, b.Draft.Title, b.Draft.TitleSort, strconv.FormatInt(b.Draft.Revision, 10), credits(b.Draft.Authors, b.AuthorUses), memberships(b.Draft.Series, b.SeriesUses)})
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
		defer src.Close()
		source, err := epub.Open(src, file.File.Size)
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
		for key, ptr := range map[string]*string{"isbn": &d.IDs.ISBN, "hardcover_book": &d.IDs.HardcoverBook, "hardcover_edition": &d.IDs.HardcoverEdition} {
			if values, present := r.PostForm[key]; present {
				if len(values) != 1 {
					http.Error(w, "Submit one value per identifier.", http.StatusBadRequest)
					return
				}
				*ptr = values[0]
			}
		}
		if raw, present := r.PostForm["credits"]; present {
			d.Authors, ok = readCredits(raw)
			if !ok {
				http.Error(w, "Invalid author list.", http.StatusBadRequest)
				return
			}
		}
		if raw, present := r.PostForm["series"]; present {
			d.Series, ok = readSeries(raw)
			if !ok {
				http.Error(w, "Invalid series list. Include a text volume or leave it blank.", http.StatusBadRequest)
				return
			}
		}
		p, err := db.PreviewEdit(ctx, id, d, source.Info().Version)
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
			if values := p.ChangedISBNs(); values != nil {
				if err := source.CheckISBNs(values); err != nil {
					http.Error(w, err.Error(), http.StatusUnprocessableEntity)
					return
				}
			}
			series, err := p.ReviewSeries(source)
			if err != nil {
				http.Error(w, "Cannot match the EPUB series safely to the catalog.", http.StatusUnprocessableEntity)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(editReview{
				IDs: p.After.IDs, Title: p.After.Title, Sort: p.After.TitleSort, Version: source.Info().Version, Review: review,
				Authors: credits(p.After.Authors, p.Before.AuthorUses), Series: memberships(series, p.Before.SeriesUses),
				CatalogOnly: p.CatalogOnly(source.Info().Version), Warnings: p.Warnings,
			})
			return
		}
		if r.PostForm.Get("review") != review {
			conflict()
			return
		}
		err = db.SaveEPUB(ctx, root, p, source)
		switch {
		case err == nil:
			w.WriteHeader(http.StatusNoContent)
		case errors.Is(err, library.ErrAfterRename):
			slog.Error("Check EPUB and catalog before continuing", "book", id, "error", err)
			http.Error(w, "EPUB replaced. Stop the service and check the file and catalog before continuing. Restore a matching backup if they disagree.", http.StatusInternalServerError)
		case errors.Is(err, library.ErrEditConflict):
			conflict()
		default:
			http.Error(w, "Could not confirm the save. Check this book before trying again.", http.StatusInternalServerError)
		}
	}
}

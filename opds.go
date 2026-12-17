package main

import (
	"crypto/sha1"
	"encoding/xml"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"slices"
	"strings"
	"time"
	"uuid"

	"golang.org/x/text/cases"
)

const feedType = "application/atom+xml;profile=opds-catalog;kind=acquisition"

var mediaTypes = map[string]string{".epub": "application/epub+zip", ".pdf": "application/pdf"}

type book struct {
	path, mediaType string
	id              uuid.UUID
	info            fs.FileInfo
}

// UUIDv5 in the URL namespace keeps existing readers' acquisition URLs valid.
func bookID(relative string) uuid.UUID {
	namespace := uuid.MustParse("6ba7b811-9dad-11d1-80b4-00c04fd430c8")
	hash := sha1.Sum(append(namespace[:], "ebook-manager/"+relative...))
	id := uuid.UUID(hash[:16])
	id[6] = id[6]&0x0f | 0x50
	id[8] = id[8]&0x3f | 0x80
	return id
}

func walkBooks(library *os.Root, visit func(book) error) error {
	return fs.WalkDir(library.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			if name == "." {
				return err
			}
			return nil // a subdirectory may disappear during a scan
		}
		if name != "." && strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		media := mediaTypes[strings.ToLower(path.Ext(name))]
		if media == "" || !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		return visit(book{name, media, bookID(name), info})
	})
}

type feed struct {
	XMLName xml.Name  `xml:"http://www.w3.org/2005/Atom feed"`
	ID      string    `xml:"id"`
	Title   string    `xml:"title"`
	Author  string    `xml:"author>name"`
	Updated time.Time `xml:"updated"`
	Links   []link    `xml:"link"`
	Entries []entry   `xml:"entry"`
}

type link struct {
	Rel    string `xml:"rel,attr"`
	Href   string `xml:"href,attr"`
	Type   string `xml:"type,attr"`
	Length *int64 `xml:"length,attr,omitempty"`
}

type entry struct {
	ID      string    `xml:"id"`
	Title   string    `xml:"title"`
	Updated time.Time `xml:"updated"`
	Content content   `xml:"content"`
	Link    link      `xml:"link"`
	sortKey string
}

type content struct {
	Type string `xml:"type,attr"`
	Text string `xml:",chardata"`
}

func catalog(library *os.Root, base string) ([]byte, error) {
	info, err := library.Stat(".")
	if err != nil {
		return nil, err
	}
	f := feed{ID: base + "/opds", Title: "Ebook library", Author: "Ebook Manager", Updated: info.ModTime().UTC()}
	for _, rel := range []string{"self", "start"} {
		f.Links = append(f.Links, link{Rel: rel, Href: f.ID, Type: feedType})
	}
	fold := cases.Fold()
	err = walkBooks(library, func(b book) error {
		name := b.info.Name()
		ext := path.Ext(name)
		title := strings.Map(func(r rune) rune {
			if r < 32 || r == 0xfffe || r == 0xffff {
				return ' '
			}
			return r
		}, strings.TrimSuffix(name, ext))
		updated, size := b.info.ModTime().UTC(), b.info.Size()
		if updated.After(f.Updated) {
			f.Updated = updated
		}
		f.Entries = append(f.Entries, entry{
			ID: "urn:uuid:" + b.id.String(), Title: title, Updated: updated,
			Content: content{"text", title + " (" + strings.ToUpper(ext[1:]) + ")"},
			Link:    link{"http://opds-spec.org/acquisition", base + "/books/" + b.id.String(), b.mediaType, &size},
			sortKey: fold.String(name),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(f.Entries, func(a, b entry) int { return strings.Compare(a.sortKey, b.sortKey) })
	body, err := xml.Marshal(f)
	return append([]byte(xml.Header), body...), err
}

func routes(library *os.Root) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /opds", func(w http.ResponseWriter, r *http.Request) {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		body, err := catalog(library, scheme+"://"+r.Host)
		if err != nil {
			http.Error(w, "Cannot read library", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", feedType)
		w.Write(body)
	})
	mux.HandleFunc("GET /books/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, err := uuid.Parse(r.PathValue("id"))
		if err != nil {
			http.Error(w, "Invalid book ID", http.StatusUnprocessableEntity)
			return
		}
		var found book
		err = walkBooks(library, func(b book) error {
			if b.id != id {
				return nil
			}
			found = b
			return fs.SkipAll
		})
		if err != nil || found.info == nil {
			http.NotFound(w, r)
			return
		}
		file, err := library.Open(found.path)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil || !os.SameFile(info, found.info) {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", found.mediaType)
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": info.Name()}))
		http.ServeContent(w, r, info.Name(), info.ModTime(), file)
	})
	return mux
}

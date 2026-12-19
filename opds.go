package main

import (
	"context"
	"database/sql"
	"encoding/xml"
	"errors"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"slices"
	"strings"
	"time"
	"uuid"

	"github.com/bryanwweber/ebook-manager/internal/library"
	"golang.org/x/text/cases"
)

const feedType = "application/atom+xml;profile=opds-catalog;kind=acquisition"

var mediaTypes = map[string]string{".epub": "application/epub+zip", ".pdf": "application/pdf"}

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
	Links   []link    `xml:"link"`
	Authors *author   `xml:"author,omitempty"`
	sortKey string
}

type content struct {
	Type string `xml:"type,attr"`
	Text string `xml:",chardata"`
}

type author struct {
	Name string `xml:"name"`
}

func catalog(ctx context.Context, db *library.DB, base string) ([]byte, error) {
	books, err := db.Books(ctx)
	if err != nil {
		return nil, err
	}
	f := feed{ID: base + "/opds", Title: "Ebook library", Author: "Ebook Manager", Updated: time.Unix(0, 0).UTC()}
	for _, rel := range []string{"self", "start"} {
		f.Links = append(f.Links, link{Rel: rel, Href: f.ID, Type: feedType})
	}
	fold := cases.Fold()
	for _, b := range books {
		if b.Updated.After(f.Updated) {
			f.Updated = b.Updated
		}
		item := entry{ID: "urn:uuid:" + b.ID, Title: b.Title, Updated: b.Updated, sortKey: fold.String(b.Sort)}
		if b.Authors != "" {
			item.Authors = &author{b.Authors}
		}
		var formats []string
		for _, file := range b.Files {
			formats = append(formats, file.Format)
			item.Links = append(item.Links, link{"http://opds-spec.org/acquisition", base + "/books/" + file.ID, mediaTypes["."+strings.ToLower(file.Format)], &file.Size})
		}
		item.Content = content{"text", b.Title + " (" + strings.Join(formats, ", ") + ")"}
		f.Entries = append(f.Entries, item)
	}
	slices.SortStableFunc(f.Entries, func(a, b entry) int { return strings.Compare(a.sortKey, b.sortKey) })
	body, err := xml.Marshal(f)
	return append([]byte(xml.Header), body...), err
}

func routes(root *os.Root, db *library.DB, proxies ...string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /opds", func(w http.ResponseWriter, r *http.Request) {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		host := r.Host
		if peer, _, err := net.SplitHostPort(r.RemoteAddr); err == nil && slices.Contains(proxies, peer) {
			if proto := r.Header.Get("X-Forwarded-Proto"); proto == "https" || proto == "http" {
				scheme = proto
			}
			if h := r.Header.Get("X-Forwarded-Host"); h != "" && !strings.Contains(h, ",") {
				if u, err := url.Parse("//" + h); err == nil && u.Host == h && u.Hostname() != "" {
					host = h
				}
			}
		}
		body, err := catalog(r.Context(), db, scheme+"://"+host)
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
		found, title, err := db.Download(r.Context(), id.String())
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			http.Error(w, "Cannot read library", 500)
			return
		}
		ext := "." + strings.ToLower(found.Format)
		if !fs.ValidPath(found.Path) || !strings.EqualFold(path.Ext(found.Path), ext) || mediaTypes[ext] == "" {
			http.NotFound(w, r)
			return
		}
		var original fs.FileInfo
		for part := found.Path; part != "."; part = path.Dir(part) {
			info, err := root.Lstat(part)
			if err != nil || strings.HasPrefix(path.Base(part), ".") || info.Mode()&os.ModeSymlink != 0 || (part == found.Path && !info.Mode().IsRegular()) {
				http.NotFound(w, r)
				return
			}
			if part == found.Path {
				original = info
			}
		}
		file, err := root.Open(found.Path)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil || !os.SameFile(original, info) || info.Size() != found.Size {
			http.NotFound(w, r)
			return
		}
		name := strings.NewReplacer("/", "_", "\\", "_").Replace(title) + ext
		w.Header().Set("Content-Type", mediaTypes[ext])
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
		http.ServeContent(w, r, name, info.ModTime(), file)
	})
	return mux
}

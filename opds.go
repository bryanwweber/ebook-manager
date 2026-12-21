package main

import (
	"database/sql"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"time"
	"uuid"

	"github.com/bryanwweber/ebook-manager/internal/library"
)

const navigationType = "application/atom+xml;profile=opds-catalog;kind=navigation"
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
}

type content struct {
	Type string `xml:"type,attr"`
	Text string `xml:",chardata"`
}

type author struct {
	Name string `xml:"name"`
}

var views = map[string]string{
	"recent":  "Recently Added",
	"titles":  "By Title",
	"authors": "By Author",
	"series":  "By Series",
	"ratings": "By Rating",
	"search":  "Search",
}

func (f *feed) section(title, href, typ string, count int, updated time.Time) {
	if count == 0 {
		return
	}
	if updated.After(f.Updated) {
		f.Updated = updated
	}
	label := fmt.Sprintf("%d books", count)
	if count == 1 {
		label = "1 book"
	}
	f.Entries = append(f.Entries, entry{
		ID:      f.ID + "#" + href,
		Title:   title,
		Updated: updated,
		Content: content{"text", label},
		Links:   []link{{Rel: "subsection", Href: href, Type: typ}},
	})
}

func (f *feed) addBooks(books []library.Book) {
	for _, b := range books {
		if b.Updated.After(f.Updated) {
			f.Updated = b.Updated
		}
		item := entry{ID: "urn:uuid:" + b.ID, Title: b.Title, Updated: b.Updated}
		if b.Authors != "" {
			item.Authors = &author{b.Authors}
		}
		var formats []string
		for _, file := range b.Files {
			formats = append(formats, file.Format)
			item.Links = append(item.Links, link{"http://opds-spec.org/acquisition", "/books/" + file.ID, mediaTypes["."+strings.ToLower(file.Format)], &file.Size})
		}
		item.Content = content{"text", b.Title + " (" + strings.Join(formats, ", ") + ")"}
		f.Entries = append(f.Entries, item)
	}
}

func catalog(r *http.Request, db *library.DB) (feed, string, error) {
	ctx := r.Context()
	kind, key := r.PathValue("kind"), r.PathValue("id")
	path := "/opds"
	f := feed{ID: "urn:uuid:" + db.CatalogID, Title: "Ebook Library", Author: "Ebook Manager", Updated: time.Unix(0, 0).UTC()}
	typ := navigationType
	group := kind == "authors" || kind == "series" || kind == "ratings"
	if kind != "" {
		if views[kind] == "" || key != "" && !group {
			return f, "", sql.ErrNoRows
		}
		path += "/" + kind
		f.Title = views[kind]
	}
	switch {
	case kind == "":
		s, err := db.Summary(ctx)
		if err != nil {
			return f, "", err
		}
		f.section(views["recent"], "/opds/recent", feedType, s.Total, s.Updated)
		f.section(views["titles"], "/opds/titles", feedType, s.Total, s.Updated)
		f.section(views["authors"], "/opds/authors", navigationType, s.Authors, s.Updated)
		f.section(views["series"], "/opds/series", navigationType, s.Series, s.Updated)
		f.section(views["ratings"], "/opds/ratings", navigationType, s.Ratings, s.Updated)
	case group && key == "":
		groups, err := db.Groups(ctx, kind)
		if err != nil {
			return f, "", err
		}
		for _, g := range groups {
			if kind == "ratings" {
				g.Name = fmt.Sprintf("%g stars", float64(g.ID)/2)
				if g.ID == 2 {
					g.Name = "1 star"
				}
			}
			f.section(fmt.Sprintf("%s (%d)", g.Name, g.Count), fmt.Sprintf("%s/%d", path, g.ID), feedType, g.Count, g.Updated)
		}
	default:
		typ = feedType
		var id int64
		if key != "" {
			var err error
			id, err = strconv.ParseInt(key, 10, 64)
			if err != nil || strconv.FormatInt(id, 10) != key {
				return f, "", sql.ErrNoRows
			}
			path += "/" + key
		}
		var search string
		if kind == "search" {
			search = strings.TrimSpace(r.URL.Query().Get("q"))
			path += "?q=" + url.QueryEscape(search)
		}
		books, err := db.Browse(ctx, kind, id, search)
		if err != nil {
			return f, "", err
		}
		if key != "" && len(books) == 0 {
			return f, "", sql.ErrNoRows
		}
		f.addBooks(books)
	}
	if kind != "" {
		f.ID += "#" + path
	}
	f.Links = []link{
		{Rel: "self", Href: path, Type: typ},
		{Rel: "start", Href: "/opds", Type: navigationType},
		{Rel: "search", Href: "/opds/search?q={searchTerms}", Type: feedType},
	}
	return f, typ, nil
}

func routes(root *os.Root, db *library.DB) http.Handler {
	mux := http.NewServeMux()
	serveCatalog := func(w http.ResponseWriter, r *http.Request) {
		f, typ, err := catalog(r, db)
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			http.Error(w, "Cannot read library", 500)
			return
		}
		body, err := xml.Marshal(f)
		if err != nil {
			http.Error(w, "Cannot encode catalog", 500)
			return
		}
		w.Header().Set("Content-Type", typ)
		w.Write(append([]byte(xml.Header), body...))
	}
	mux.HandleFunc("GET /opds", serveCatalog)
	mux.HandleFunc("GET /opds/{kind}", serveCatalog)
	mux.HandleFunc("GET /opds/{kind}/{id}", serveCatalog)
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

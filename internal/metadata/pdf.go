package metadata

import (
	"bytes"
	"cmp"
	"errors"
	"io"
	"strings"

	"github.com/beevik/etree"
	"github.com/benoitkugler/pdf/model"
	"github.com/benoitkugler/pdf/reader/file"
	"github.com/benoitkugler/pdf/reader/parser"
	"github.com/benoitkugler/pdf/reader/streams"
	"golang.org/x/text/encoding/unicode"
)

func pdf(r *io.SectionReader) (m Metadata, err error) {
	// The PDF reader loads the object table and streams in memory. Skip
	// extraction for very large files, which can still be served as usual.
	if r.Size() > 256<<20 {
		return m, errors.New("PDF exceeds extraction limit")
	}
	// A malformed object in the third-party parser must not stop the watcher.
	defer func() {
		if recover() != nil {
			err = errors.New("invalid PDF metadata")
		}
	}()
	doc, err := file.Read(r, nil)
	if err != nil {
		return m, err
	}
	root, _ := doc.ResolveObject(doc.Root).(model.ObjDict)
	pages, _ := doc.ResolveObject(root["Pages"]).(model.ObjDict)
	if count, ok := doc.ResolveObject(pages["Count"]).(model.ObjInt); ok && count > 0 {
		m.PageCount = int(count)
	}
	if stream, ok := doc.ResolveObject(root["Metadata"]).(model.ObjStream); ok {
		m.readXMP(stream)
	}
	text := func(obj model.Object) string {
		s, _ := file.IsString(doc.ResolveObject(obj))
		if strings.HasPrefix(s, "\xfe\xff") || strings.HasPrefix(s, "\xff\xfe") {
			s, _ = unicode.UTF16(unicode.BigEndian, unicode.UseBOM).NewDecoder().String(s)
		} else if strings.HasPrefix(s, "\xef\xbb\xbf") {
			s = s[3:]
		} else {
			s = model.PdfDocEncodingToString([]byte(s))
		}
		return strings.TrimSpace(strings.ReplaceAll(s, "\x00", ""))
	}
	if len(m.Languages) == 0 {
		m.addLanguage(text(root["Lang"]))
	}
	if doc.Info != nil {
		info, _ := doc.ResolveObject(*doc.Info).(model.ObjDict)
		m.Title = cmp.Or(m.Title, text(info["Title"]))
		m.Description = cmp.Or(m.Description, text(info["Subject"]))
		m.Publisher = cmp.Or(m.Publisher, text(info["Publisher"]))
		if len(m.Authors) == 0 {
			for name := range strings.SplitSeq(text(info["Author"]), ";") {
				if name = strings.TrimSpace(name); name != "" {
					m.Authors = append(m.Authors, SortableName{Name: name})
				}
			}
		}
		for _, kind := range []model.Name{"ISBN", "DOI"} {
			m.addIdentifier(string(kind), text(info[kind]))
		}
	}
	return m, nil
}

const calibreNS = "http://calibre-ebook.com/xmp-namespace"

func childText(e *etree.Element, name string) string {
	if child := e.SelectElement(name); child != nil {
		return strings.TrimSpace(child.Text())
	}
	return ""
}

func (m *Metadata) readXMP(stream model.ObjStream) {
	filters, err := parser.ParseDirectFilters(stream.Args["Filter"], stream.Args["DecodeParms"])
	if err != nil {
		return
	}
	src, err := streams.DecodeFilters(filters, bytes.NewReader(stream.Content))
	if err != nil {
		return
	}
	data, err := readLimited(src, maxXML)
	if err != nil {
		return
	}
	doc := etree.NewDocument()
	if doc.ReadFromBytes(data) != nil {
		return
	}
	var authorSort string
	for _, desc := range doc.FindElements("//Description") {
		for _, attr := range desc.Attr {
			m.xmpValue(attr.NamespaceURI(), attr.Key, strings.TrimSpace(attr.Value))
		}
		for _, field := range desc.ChildElements() {
			ns := field.NamespaceURI()
			if ns == calibreNS && field.Tag == "series" {
				m.addSeries(childText(field, "value"), "", childText(field, "series_index"))
				continue
			}
			if ns == calibreNS && field.Tag == "author_sort" {
				authorSort = strings.TrimSpace(field.Text())
				continue
			}
			items := field.FindElements("*/li")
			if ns == "http://ns.adobe.com/xap/1.0/" && field.Tag == "Identifier" {
				for _, item := range items {
					m.addIdentifier(childText(item, "Scheme"), cmp.Or(childText(item, "value"), item.Text()))
				}
				continue
			}
			if len(items) == 0 {
				m.xmpValue(ns, field.Tag, strings.TrimSpace(field.Text()))
				continue
			}
			// Localized titles and descriptions can carry an explicit default.
			for _, item := range items {
				if (field.Tag == "title" || field.Tag == "description") && item.SelectAttrValue("xml:lang", "") == "x-default" {
					m.xmpValue(ns, field.Tag, strings.TrimSpace(item.Text()))
					break
				}
			}
			for _, item := range items {
				m.xmpValue(ns, field.Tag, strings.TrimSpace(item.Text()))
			}
		}
	}
	if len(m.Authors) == 1 && authorSort != "" {
		m.Authors[0].Sort = authorSort
	}
}

func (m *Metadata) xmpValue(ns, key, value string) {
	if value == "" {
		return
	}
	switch ns {
	case "http://purl.org/dc/elements/1.1/":
		switch key {
		case "title":
			m.Title = cmp.Or(m.Title, value)
		case "creator":
			m.Authors = append(m.Authors, SortableName{Name: value})
		case "description":
			m.Description = cmp.Or(m.Description, value)
		case "language":
			m.addLanguage(value)
		case "publisher":
			m.Publisher = cmp.Or(m.Publisher, value)
		case "identifier":
			m.addIdentifier("", value)
		case "date":
			m.PublicationDate = cmp.Or(m.PublicationDate, publicationDate(value))
		}
	case calibreNS:
		switch key {
		case "rating":
			m.setRating(value)
		case "title_sort":
			m.TitleSort = value
		}
	case "http://ns.adobe.com/pdfx/1.3/", "http://prismstandard.org/namespaces/basic/2.0/", "http://prismstandard.org/namespaces/basic/3.0/":
		switch key {
		case "isbn", "doi":
			m.addIdentifier(key, value)
		case "publicationDate":
			m.PublicationDate = cmp.Or(publicationDate(value), m.PublicationDate)
		}
	}
}

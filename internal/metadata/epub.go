package metadata

import (
	"archive/zip"
	"bytes"
	"cmp"
	"encoding/xml"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"io/fs"
	"net/url"
	"path"
	"slices"
	"strings"
)

type packageItem struct {
	MediaType  string `xml:"media-type,attr"`
	ID         string `xml:"id,attr"`
	Href       string `xml:"href,attr"`
	Properties string `xml:"properties,attr"`
}

type field struct {
	XMLName  xml.Name
	ID       string `xml:"id,attr"`
	Text     string `xml:",chardata"`
	Name     string `xml:"name,attr"`
	Content  string `xml:"content,attr"`
	Role     string `xml:"role,attr"`
	FileAs   string `xml:"file-as,attr"`
	Scheme   string `xml:"scheme,attr"`
	Event    string `xml:"event,attr"`
	Property string `xml:"property,attr"`
	Refines  string `xml:"refines,attr"`
}

func epub(r io.ReaderAt, size int64) (Metadata, error) {
	var m Metadata
	z, err := zip.NewReader(r, size)
	if err != nil {
		return m, err
	}
	pkg, err := readPackage(z)
	if err != nil {
		return m, err
	}
	coverID := m.readFields(pkg.Metadata.Fields)
	for _, item := range pkg.Items {
		if (coverID != "" && item.ID == coverID) || slices.Contains(strings.Fields(item.Properties), "cover-image") {
			m.readCover(z, pkg.Path, item.Href)
			if m.Cover != nil {
				break
			}
		}
	}
	return m, nil
}

type epubPackage struct {
	XMLName  xml.Name `xml:"package"`
	Path     string   `xml:"-"`
	Metadata struct {
		Fields []field `xml:",any"`
	} `xml:"metadata"`
	Items []packageItem `xml:"manifest>item"`
	Spine []struct {
		IDRef string `xml:"idref,attr"`
	} `xml:"spine>itemref"`
}

func readPackage(z *zip.Reader) (epubPackage, error) {
	var pkg epubPackage
	var index struct {
		XMLName xml.Name `xml:"container"`
		Roots   []struct {
			Path string `xml:"full-path,attr"`
		} `xml:"rootfiles>rootfile"`
	}
	if err := readXML(z, "META-INF/container.xml", &index); err != nil {
		return pkg, err
	}
	if len(index.Roots) == 0 {
		return pkg, errors.New("missing EPUB rootfile")
	}
	opf := index.Roots[0].Path
	if err := readXML(z, opf, &pkg); err != nil {
		return pkg, err
	}
	pkg.Path = opf
	return pkg, nil
}

func readXML(z *zip.Reader, name string, out any) error {
	data, err := xmlBytes(z, name)
	if err != nil {
		return err
	}
	return xml.Unmarshal(data, out)
}

func xmlBytes(z *zip.Reader, name string) ([]byte, error) {
	f, err := z.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readLimited(f, maxXML)
}

// EPUB 3 refines an element by ID, often after the element it describes.
// EPUB 2 stores the same information in attributes or named meta elements.
func (m *Metadata) readFields(fields []field) string {
	named := map[string]string{}
	refs := map[string]map[string]string{}
	for _, f := range fields {
		if f.XMLName.Local != "meta" {
			continue
		}
		if f.Name != "" {
			named[strings.ToLower(f.Name)] = strings.TrimSpace(f.Content)
		}
		if id, ok := strings.CutPrefix(f.Refines, "#"); ok && id != "" {
			if refs[id] == nil {
				refs[id] = map[string]string{}
			}
			refs[id][f.Property] = strings.TrimSpace(f.Text)
		}
	}
	for _, f := range fields {
		value := strings.TrimSpace(f.Text)
		if value == "" {
			continue
		}
		ref := refs[f.ID]
		sort := cmp.Or(ref["file-as"], strings.TrimSpace(f.FileAs))
		switch f.XMLName.Local {
		case "title":
			if m.Title == "" || ref["title-type"] == "main" {
				m.Title, m.TitleSort = value, sort
			}
		case "creator", "contributor":
			role := strings.ToLower(strings.TrimSpace(cmp.Or(ref["role"], f.Role)))
			if role == "aut" || role == "author" || (role == "" && f.XMLName.Local == "creator") {
				m.Authors = append(m.Authors, SortableName{value, sort})
			}
		case "publisher":
			m.Publisher = cmp.Or(m.Publisher, value)
		case "description":
			m.Description = cmp.Or(m.Description, value)
		case "language":
			m.addLanguage(value)
		case "date":
			if f.Event == "publication" || (f.Event == "" && m.PublicationDate == "") {
				m.PublicationDate = cmp.Or(publicationDate(value), m.PublicationDate)
			}
		case "identifier":
			kind := cmp.Or(f.Scheme, ref["identifier-type"])
			switch kind {
			case "02", "15":
				kind = "isbn"
			case "06":
				kind = "doi"
			}
			m.addIdentifier(kind, value)
		case "meta":
			if f.Property == "belongs-to-collection" && ref["collection-type"] == "series" {
				m.addSeries(value, sort, ref["group-position"])
			}
		}
	}
	m.TitleSort = cmp.Or(m.TitleSort, named["calibre:title_sort"])
	if len(m.Series) == 0 {
		m.addSeries(named["calibre:series"], "", named["calibre:series_index"])
	}
	m.setRating(named["calibre:rating"])
	if len(m.Authors) == 1 && m.Authors[0].Sort == "" {
		m.Authors[0].Sort = named["calibre:author_sort"]
	}
	return named["cover"]
}

func (m *Metadata) readCover(z *zip.Reader, opf, href string) {
	u, err := url.Parse(href)
	if err != nil || u.IsAbs() || u.Host != "" || path.IsAbs(u.Path) || strings.Contains(u.Path, "\\") {
		return
	}
	name := path.Join(path.Dir(opf), u.Path)
	if !fs.ValidPath(name) {
		return
	}
	f, err := z.Open(name)
	if err != nil {
		return
	}
	defer f.Close()
	data, err := readLimited(f, 12<<20)
	if err != nil {
		return
	}
	_, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return
	}
	switch format {
	case "jpeg":
		m.CoverExt = ".jpg"
	case "png", "gif":
		m.CoverExt = "." + format
	default:
		return
	}
	m.Cover = data
}

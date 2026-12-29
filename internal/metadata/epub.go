package metadata

import (
	"archive/zip"
	"bytes"
	"cmp"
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

	"github.com/bryanwweber/ebook-manager/internal/epub"
)

func extractEPUB(r io.ReaderAt, size int64) (Metadata, error) {
	m, err := readEPUB(r, size)
	return m.Metadata, err
}

// Keep original position text during verification. Numeric catalog positions
// alone cannot distinguish issue 10 from issue 1 in volume 1.
type epubMetadata struct {
	Metadata
	positions map[string]string
}

func readEPUB(r io.ReaderAt, size int64) (epubMetadata, error) {
	var m epubMetadata
	z, err := zip.NewReader(r, size)
	if err != nil {
		return m, err
	}
	pkg, err := epub.ReadPackage(z)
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

// EPUB 3 refines an element by ID, often after the element it describes.
// EPUB 2 stores the same information in attributes or named meta elements.
func (m *epubMetadata) readFields(fields []epub.Field) string {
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
			role := cmp.Or(ref["role"], f.Role)
			if epub.IsAuthor(f.XMLName.Local, role) {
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
				if m.positions == nil {
					m.positions = make(map[string]string)
				}
				m.positions[value] = ref["group-position"]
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

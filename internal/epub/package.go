// Package epub reads, validates and rewrites EPUB archives. It works on book data
// independently of catalog storage, display conventions and file publication.
package epub

import (
	"archive/zip"
	"encoding/xml"
	"errors"
	"io"
	"net/url"
	"path"
	"slices"
	"strings"
)

const maxXML = 4 << 20

type Item struct {
	MediaType  string `xml:"media-type,attr"`
	ID         string `xml:"id,attr"`
	Href       string `xml:"href,attr"`
	Properties string `xml:"properties,attr"`
}

type Field struct {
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

// UnmarshalXML keeps extension names from shadowing metadata. Unqualified
// names remain readable for older books that omit namespace declarations.
func (f *Field) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	ns := dcNS
	if start.Name.Local == "meta" {
		ns = opfNS
	}
	if start.Name.Space != "" && start.Name.Space != ns {
		return d.Skip()
	}
	start.Attr = slices.DeleteFunc(start.Attr, func(a xml.Attr) bool {
		switch a.Name.Local {
		case "file-as", "role", "scheme", "event":
			return a.Name.Space != "" && a.Name.Space != opfNS
		default:
			return a.Name.Space != ""
		}
	})
	type field Field
	return d.DecodeElement((*field)(f), &start)
}

// Package contains the OPF fields used for extraction and structural checks.
// It omits unrecognized XML and must never be serialized back into a book.
type Package struct {
	XMLName  xml.Name `xml:"package"`
	Path     string   `xml:"-"`
	Metadata struct {
		Fields []Field `xml:",any"`
	} `xml:"metadata"`
	Items []Item `xml:"manifest>item"`
	Spine []struct {
		IDRef string `xml:"idref,attr"`
	} `xml:"spine>itemref"`
}

// ReadPackage reads the first rendition, including from multi-rendition books.
// Inspect applies stricter requirements for editing.
func ReadPackage(z *zip.Reader) (Package, error) {
	var pkg Package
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
	for i := range pkg.Metadata.Fields {
		f := &pkg.Metadata.Fields[i]
		if id, err := refinementID(opf, f.Refines); err == nil && id != "" {
			f.Refines = "#" + id
		}
	}
	return pkg, nil
}

// refinementID resolves a refines URL against the package. An empty ID
// never targets a package element, even if another resource shares its ID.
func refinementID(opf, ref string) (string, error) {
	if !strings.Contains(ref, "#") {
		return "", nil
	}
	u, err := url.Parse(strings.TrimSpace(ref))
	if err != nil || u.IsAbs() || u.Host != "" || path.IsAbs(u.Path) || u.RawQuery != "" || u.ForceQuery {
		return "", errors.New("unsupported EPUB refinement URL")
	}
	if u.Path != "" && path.Join(path.Dir(opf), u.Path) != opf {
		return "", nil
	}
	return u.Fragment, nil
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
	data, err := io.ReadAll(io.LimitReader(f, maxXML+1))
	if len(data) > maxXML {
		return nil, errors.New("oversized metadata")
	}
	return data, err
}

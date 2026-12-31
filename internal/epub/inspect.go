package epub

import (
	"archive/zip"
	"errors"
	"io"
	"strings"

	"github.com/beevik/etree"
)

const (
	containerNS = "urn:oasis:names:tc:opendocument:xmlns:container"
	opfNS       = "http://www.idpf.org/2007/opf"
	dcNS        = "http://purl.org/dc/elements/1.1/"
)

// Info identifies the package without normalizing the publication identifier.
type Info struct {
	PackagePath, Version, Identifier string
}

// Inspect checks whether the editor can address one package safely.
// It does not validate individual edits or read chapter and image payloads.
// Call Validate before publishing a replacement.
func Inspect(r io.ReaderAt, size int64) (Info, error) {
	_, p, err := openPackage(r, size)
	if err != nil {
		return Info{}, err
	}
	return p.Info, nil
}

func openPackage(r io.ReaderAt, size int64) (*zip.Reader, *packageDocument, error) {
	if size <= 0 || size > MaxSize {
		return nil, nil, errInvalidEPUB
	}
	z, err := zip.NewReader(r, size)
	if err != nil {
		return nil, nil, errInvalidEPUB
	}
	p, err := inspectPackage(z)
	return z, p, err
}

// Keep the original elements for targeted edits. The catalog extractor
// intentionally flattens refinements and drops unfamiliar XML.
type packageDocument struct {
	Info
	values   []Field
	doc      *etree.Document
	metadata *etree.Element
	ids      map[string]*etree.Element
}

func inspectPackage(z *zip.Reader) (*packageDocument, error) {
	values, err := checkStructure(z)
	if err != nil {
		return nil, err
	}
	for _, f := range z.File {
		// zip.Reader.Open normalizes backslashes, while replacing an
		// archive member requires its exact name.
		if strings.Contains(f.Name, "\\") {
			return nil, errInvalidEPUB
		}
		if f.Name == "META-INF/signatures.xml" {
			return nil, errors.New("cannot edit a signed EPUB")
		}
	}
	container, err := readDocument(z, "META-INF/container.xml", nil)
	if err != nil {
		return nil, err
	}
	root := container.Root()
	if root.Tag != "container" || root.NamespaceURI() != containerNS {
		return nil, errInvalidEPUB
	}
	roots := onlyChild(root, containerNS, "rootfiles")
	if roots == nil {
		return nil, errInvalidEPUB
	}
	file := onlyChild(roots, containerNS, "rootfile")
	if file == nil {
		return nil, errors.New("editing requires exactly one EPUB rootfile")
	}

	// encoding/xml uses local attribute names in the import path. Reject
	// competing full-path values so both parsers select the same package.
	for _, a := range file.Attr {
		if a.Key == "full-path" && a.Space != "" {
			return nil, errInvalidEPUB
		}
	}
	path := attribute(file, "full-path")
	ids := make(map[string]*etree.Element)
	doc, err := readDocument(z, path, ids)
	if err != nil {
		return nil, err
	}
	root = doc.Root()
	if root.Tag != "package" || root.NamespaceURI() != opfNS {
		return nil, errInvalidEPUB
	}
	version := attribute(root, "version")
	if version != "2.0" && version != "3.0" {
		return nil, errors.New("unsupported EPUB package version")
	}
	fields := onlyChild(root, opfNS, "metadata")
	if fields == nil {
		return nil, errors.New("editing requires exactly one package metadata element")
	}
	id := ids[attribute(root, "unique-identifier")]
	if id == nil || id.Parent() != fields || id.Tag != "identifier" || id.NamespaceURI() != dcNS {
		return nil, errors.New("cannot identify the EPUB publication identifier")
	}
	// Element.Text stops at processing instructions. Collect all direct
	// character data, just as the importer's XML decoder does.
	var identifier strings.Builder
	for _, token := range id.Child {
		switch node := token.(type) {
		case *etree.CharData:
			identifier.WriteString(node.Data)
		case *etree.Element:
			return nil, errInvalidEPUB
		}
	}
	if strings.TrimSpace(identifier.String()) == "" {
		return nil, errors.New("empty EPUB publication identifier")
	}
	return &packageDocument{
		Info:     Info{PackagePath: path, Version: version, Identifier: identifier.String()},
		values:   values,
		doc:      doc,
		metadata: fields,
		ids:      ids,
	}, nil
}

func readDocument(z *zip.Reader, path string, ids map[string]*etree.Element) (*etree.Document, error) {
	data, err := xmlBytes(z, path)
	if err != nil {
		return nil, errInvalidEPUB
	}
	doc := etree.NewDocument()
	doc.ReadSettings.PreserveDuplicateAttrs = true
	doc.ReadSettings.PreserveCData = true
	if err := doc.ReadFromBytes(data); err != nil || len(doc.ChildElements()) != 1 {
		return nil, errInvalidEPUB
	}
	for _, token := range doc.Child {
		if data, ok := token.(*etree.CharData); ok && strings.TrimSpace(strings.TrimPrefix(data.Data, "\uFEFF")) != "" {
			return nil, errInvalidEPUB
		}
	}
	if err := checkElements(doc.Root(), ids); err != nil {
		return nil, err
	}
	return doc, nil
}

// etree's unprefixed SelectAttr also matches attributes in other namespaces.
func attribute(e *etree.Element, key string) string {
	for _, a := range e.Attr {
		if a.Space == "" && a.Key == key {
			return a.Value
		}
	}
	return ""
}

func onlyChild(e *etree.Element, namespace, tag string) *etree.Element {
	var found *etree.Element
	for _, child := range e.ChildElements() {
		// The importer matches local names. Do not select a different
		// element if an extension uses the same name.
		if child.Tag == tag {
			if found != nil || child.NamespaceURI() != namespace {
				return nil
			}
			found = child
		}
	}
	return found
}

func checkElements(e *etree.Element, ids map[string]*etree.Element) error {
	attrs := make(map[string]bool)
	for _, a := range e.Attr {
		// Go's XML decoder loses the distinction between literal whitespace
		// and character references. Rewriting either as the other can change
		// an attribute's meaning in standards-compliant readers.
		if ids != nil && strings.ContainsAny(a.Value, "\r\n\t") {
			return errors.New("cannot safely preserve whitespace in EPUB package attributes")
		}
		key := a.FullKey()
		if attrs[key] {
			return errInvalidEPUB
		}
		attrs[key] = true
	}
	if id := attribute(e, "id"); ids != nil && id != "" {
		if ids[id] != nil {
			return errors.New("duplicate EPUB package ID")
		}
		ids[id] = e
	}
	for _, child := range e.ChildElements() {
		if err := checkElements(child, ids); err != nil {
			return err
		}
	}
	return nil
}

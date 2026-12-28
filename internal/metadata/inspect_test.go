package metadata

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
)

const (
	rootfile   = `<rootfile full-path="OPS/text.opf" media-type="application/oebps-package+xml"/>`
	container  = `<container xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles>` + rootfile + `</rootfiles></container>`
	packageXML = `<p:package xmlns:p="http://www.idpf.org/2007/opf" xmlns:ext="urn:extra"
		version="3.0" unique-identifier="pub">
		<p:metadata xmlns:d="http://purl.org/dc/elements/1.1/">
			<d:identifier id="isbn">9780000000002</d:identifier>
			<d:identifier ext:id="unrelated" id="pub">urn:uuid:<?split text?>example</d:identifier>
			<d:title>Title</d:title><d:language>en</d:language>
			<ext:custom id="custom">keep me</ext:custom>
		</p:metadata>
		<p:manifest><p:item id="ch" href="ch.xhtml" media-type="application/xhtml+xml"/></p:manifest>
		<p:spine><p:itemref idref="ch"/></p:spine>
	</p:package>
`
)

func inspectionFixture(t *testing.T, index, opf string, extra ...string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	add := func(name, value string) {
		out, err := w.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := out.Write([]byte(value)); err != nil {
			t.Fatal(err)
		}
	}
	add("mimetype", "application/epub+zip")
	add("META-INF/container.xml", index)
	add("OPS/text.opf", opf)
	add("OPS/ch.xhtml", "Chapter")
	for _, name := range extra {
		add(name, "extra")
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestInspectEPUB(t *testing.T) {
	for _, version := range []string{"2.0", "3.0"} {
		src := inspectionFixture(t, container, strings.Replace(packageXML, "3.0", version, 1))
		info, err := InspectEPUB(bytes.NewReader(src), int64(len(src)))
		if err != nil || info != (EPUBInfo{"OPS/text.opf", version, "urn:uuid:example"}) {
			t.Fatal(info, err)
		}
		z, err := zip.NewReader(bytes.NewReader(src), int64(len(src)))
		if err != nil {
			t.Fatal(err)
		}
		p, err := inspectPackage(z)
		if err != nil {
			t.Fatal(err)
		}
		e := p.ids["custom"]
		if e == nil || e.Parent() != p.metadata || e.Text() != "keep me" || e.NamespaceURI() != "urn:extra" ||
			p.ids["ch"] == nil || p.metadata.Parent() != p.doc.Root() {
			t.Fatal("did not retain package elements and their original namespaces")
		}
	}
}

func TestInspectionRestrictionsDoNotChangeImports(t *testing.T) {
	for name, src := range map[string][]byte{
		"signed":              inspectionFixture(t, container, packageXML, "META-INF/signatures.xml"),
		"multiple rootfiles":  inspectionFixture(t, strings.Replace(container, rootfile, rootfile+rootfile, 1), packageXML),
		"unsupported version": inspectionFixture(t, container, strings.Replace(packageXML, "3.0", "4.0", 1)),
	} {
		t.Run(name, func(t *testing.T) {
			r, size := bytes.NewReader(src), int64(len(src))
			if err := ValidateEPUB(t.Context(), r, size); err != nil {
				t.Fatal(err)
			}
			if _, err := InspectEPUB(r, size); err == nil {
				t.Fatal("accepted for editing")
			}
		})
	}
}

func TestInspectRejectsUnsafePackage(t *testing.T) {
	change := func(from, to string) []byte {
		return inspectionFixture(t, container, strings.Replace(packageXML, from, to, 1))
	}
	for name, src := range map[string][]byte{
		"conflicting paths":   inspectionFixture(t, strings.Replace(container, "full-path=", `xmlns:x="urn:other" x:full-path="other.opf" full-path=`, 1), packageXML),
		"backslash signature": inspectionFixture(t, container, packageXML, `META-INF\signatures.xml`),
		"duplicate entry":     inspectionFixture(t, container, packageXML, "OPS/text.opf"),
		"rights":              inspectionFixture(t, container, packageXML, "META-INF/rights.xml"),
		"duplicate ID":        change(`id="custom"`, `id="pub"`),
		"duplicate attribute": change(`id="pub"`, `id="pub" id="other"`),
		"missing identifier":  change(`unique-identifier="pub"`, `unique-identifier="missing"`),
		"foreign identifier":  change(dcNS, "urn:wrong"),
		"wrong target":        change(`unique-identifier="pub"`, `unique-identifier="ch"`),
		"duplicate metadata":  change(`</p:metadata>`, `</p:metadata><p:metadata/>`),
		"malformed XML":       change(`</p:metadata>`, `</private-content>`),
		"oversize XML":        change("keep me", strings.Repeat("x", maxXML)),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := InspectEPUB(bytes.NewReader(src), int64(len(src))); err == nil || strings.Contains(err.Error(), "private-content") {
				t.Fatal(err)
			}
		})
	}
}

func TestInspectionDoesNotReplaceFullValidation(t *testing.T) {
	src := bytes.Replace(inspectionFixture(t, container, packageXML), []byte("Chapter"), []byte("Damaged"), 1)
	r, size := bytes.NewReader(src), int64(len(src))
	if _, err := InspectEPUB(r, size); err != nil {
		t.Fatal(err)
	}
	if err := ValidateEPUB(t.Context(), r, size); err == nil {
		t.Fatal("missed corrupt chapter")
	}
}

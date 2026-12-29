package metadata

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"fmt"
	"image"
	"image/png"
	"slices"
	"strings"
	"testing"
)

func makeEPUB(t *testing.T, fields, manifest string, cover []byte) []byte {
	t.Helper()
	return zipFiles(t, map[string][]byte{
		"META-INF/container.xml": []byte(`<container xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles>
          <rootfile full-path="OPS/content.opf" media-type="application/oebps-package+xml"/>
        </rootfiles></container>`),
		"OPS/content.opf": []byte(`<package xmlns="http://www.idpf.org/2007/opf">
          <metadata xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:opf="http://www.idpf.org/2007/opf">` + fields + `</metadata>
          <manifest>` + manifest + `</manifest></package>`),
		"images/front cover.png": cover,
	})
}

func zipFiles(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, data := range files {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func extract(t *testing.T, format string, data []byte) Metadata {
	t.Helper()
	m, err := Extract(bytes.NewReader(data), int64(len(data)), format)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestEPUB3(t *testing.T) {
	var cover bytes.Buffer
	if err := png.Encode(&cover, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	data := makeEPUB(t, `
        <dc:title>Subtitle</dc:title><dc:title id="t">The Sun &amp; Moon</dc:title>
        <meta refines="#t" property="title-type">main</meta>
        <meta refines="#t" property="file-as">Sun &amp; Moon, The</meta>
        <dc:creator id="c">Ada Doe</dc:creator><dc:creator id="e">An Editor</dc:creator>
        <meta refines="#c" property="file-as">Doe, Ada</meta><meta refines="#c" property="role">aut</meta>
        <meta refines="#e" property="role">edt</meta><dc:creator>Coauthor</dc:creator>
        <dc:publisher>Press</dc:publisher><dc:language>en-US</dc:language><dc:language>de</dc:language>
        <dc:date>2025-02-01T02:03:04Z</dc:date><dc:description>About it.</dc:description>
        <dc:identifier id="i">9780000000002</dc:identifier>
        <meta refines="#i" property="identifier-type" scheme="onix:codelist5">15</meta>
        <dc:identifier>urn:uuid:abc</dc:identifier>
        <meta property="belongs-to-collection" id="s">Sky</meta>
        <meta refines="#s" property="collection-type">series</meta>
        <meta refines="#s" property="group-position">1.50</meta>
        <meta property="belongs-to-collection" id="unrelated">My shelf</meta>
        <meta property="belongs-to-collection" id="s2">Universe</meta>
        <meta refines="#s2" property="collection-type">series</meta>
        <meta refines="#s2" property="group-position">0</meta>`,
		`<item properties="other cover-image" href="../images/front%20cover.png"/>`, cover.Bytes())
	m := extract(t, "EPUB", data)
	if m.Title != "The Sun & Moon" || m.TitleSort != "Sun & Moon, The" || m.Publisher != "Press" || m.PublicationDate != "2025-02-01" || m.Description != "About it." {
		t.Fatal(m)
	}
	if !slices.Equal(m.Authors, []SortableName{{"Ada Doe", "Doe, Ada"}, {"Coauthor", ""}}) || !slices.Equal(m.Languages, []string{"eng", "deu"}) {
		t.Fatal(m)
	}
	if !slices.Equal(m.Identifiers, []Identifier{{"isbn", "9780000000002"}, {"uuid", "abc"}}) {
		t.Fatal(m)
	}
	if len(m.Series) != 2 || m.Series[0].Name != "Sky" || *m.Series[0].Position != 1.5 || m.Series[0].PositionText != "1.50" || *m.Series[1].Position != 0 {
		t.Fatal(m)
	}
	if m.CoverExt != ".png" || !bytes.Equal(m.Cover, cover.Bytes()) {
		t.Fatal("missing cover")
	}
}

func TestEPUB2(t *testing.T) {
	data := makeEPUB(t, `
        <dc:title>  Title  </dc:title><dc:creator opf:file-as="Doe, A" opf:role="aut">A Doe</dc:creator>
        <dc:creator opf:role="ill">Illustrator</dc:creator>
        <dc:identifier opf:scheme="ISBN">0123456789</dc:identifier>
        <dc:date opf:event="modification">2020-01-01</dc:date><dc:date opf:event="publication">2007</dc:date>
        <meta name="calibre:series" content="Demo"/><meta name="calibre:series_index" content="NaN"/>
        <meta name="calibre:rating" content="8.00"/>
        <meta name="cover" content="image"/>`, `<item id="image" href="https://example.invalid/cover.jpg"/>`, nil)
	m := extract(t, "epub", data)
	if m.Title != "Title" || m.PublicationDate != "2007" || m.Rating == nil || *m.Rating != 8 || m.Cover != nil ||
		!slices.Equal(m.Authors, []SortableName{{"A Doe", "Doe, A"}}) || !slices.Equal(m.Identifiers, []Identifier{{"isbn", "0123456789"}}) ||
		len(m.Series) != 1 || m.Series[0].Position != nil || m.Series[0].Name != "Demo" {
		t.Fatal(m)
	}
}

func TestEPUBTitleNamespaces(t *testing.T) {
	for _, fields := range []string{
		`<dc:title id="t">The Sea</dc:title>
		<meta refines="content.opf#%74" property="file-as">Sea, The</meta>
		<meta refines="chapter.xhtml#t" property="file-as">Other</meta>`,
		`<ext:title xmlns:ext="urn:extra">Other</ext:title>
		<dc:title xmlns:ext="urn:extra" opf:file-as="Sea, The" ext:file-as="Keep">The Sea</dc:title>`,
		`<dc:title xmlns:ext="urn:extra" id="t" ext:id="other">The Sea</dc:title>
		<meta refines="#t" property="file-as">Sea, The</meta>
		<ext:meta xmlns:ext="urn:extra" refines="#t" property="file-as">Keep</ext:meta>`,
	} {
		m := extract(t, "epub", makeEPUB(t, fields, "", nil))
		if m.Title != "The Sea" || m.TitleSort != "Sea, The" {
			t.Errorf("got title %q, sort %q", m.Title, m.TitleSort)
		}
	}
}

func TestBrokenMetadata(t *testing.T) {
	for _, format := range []string{"EPUB", "PDF", "UNKNOWN"} {
		if _, err := Extract(strings.NewReader("bad"), 3, format); err == nil {
			t.Error(format)
		}
	}
	for _, data := range [][]byte{makeEPUB(t, "<broken>", "", nil), makeEPUB(t, strings.Repeat("x", maxXML+1), "", nil)} {
		if _, err := Extract(bytes.NewReader(data), int64(len(data)), "EPUB"); err == nil {
			t.Error("accepted invalid OPF")
		}
	}
}

func makePDF(t *testing.T, xmp string) []byte {
	t.Helper()
	var compressed bytes.Buffer
	z := zlib.NewWriter(&compressed)
	if _, err := z.Write([]byte(xmp)); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R /Lang (fr-CA) /Metadata 5 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 20 20] >>",
		"<< /Title <FEFF00430061006600E9> /Author (Doe, Jo; B Smith) /Subject (Summary) /CreationDate (D:20260301) >>",
		fmt.Sprintf("<< /Type /Metadata /Subtype /XML /Filter /FlateDecode /Length %d >>\nstream\n%s\nendstream", compressed.Len(), compressed.Bytes()),
	}
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n")
	var offsets []int
	for i, object := range objects {
		offsets = append(offsets, buf.Len())
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", i+1, object)
	}
	start := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R /Info 4 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, start)
	return buf.Bytes()
}

func TestPDF(t *testing.T) {
	m := extract(t, "PDF", makePDF(t, "<bad>"))
	if m.Title != "Café" || m.Description != "Summary" || m.PageCount != 1 || m.PublicationDate != "" ||
		!slices.Equal(m.Authors, []SortableName{{"Doe, Jo", ""}, {"B Smith", ""}}) || !slices.Equal(m.Languages, []string{"fra"}) {
		t.Fatal(m)
	}
	m = extract(t, "PDF", makePDF(t, `<x:xmpmeta xmlns:x="adobe:ns:meta/">
        <rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#">
        <rdf:Description xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:prism="http://prismstandard.org/namespaces/basic/2.0/" prism:doi="10.0/example">
        <dc:title><rdf:Alt><rdf:li xml:lang="fr">Traduit</rdf:li><rdf:li xml:lang="x-default">Original</rdf:li></rdf:Alt></dc:title>
        <dc:creator><rdf:Seq><rdf:li>First</rdf:li><rdf:li>Second</rdf:li></rdf:Seq></dc:creator>
        <dc:publisher><rdf:Bag><rdf:li>Publisher</rdf:li></rdf:Bag></dc:publisher>
        <dc:language>it</dc:language><dc:date>2011-05</dc:date>
        </rdf:Description></rdf:RDF></x:xmpmeta>`))
	if m.Title != "Original" || m.Description != "Summary" || m.Publisher != "Publisher" || m.PageCount != 1 || m.PublicationDate != "2011-05" ||
		!slices.Equal(m.Authors, []SortableName{{"First", ""}, {"Second", ""}}) || !slices.Equal(m.Languages, []string{"ita"}) ||
		!slices.Equal(m.Identifiers, []Identifier{{"doi", "10.0/example"}}) {
		t.Fatal(m)
	}
}

func TestCalibreXMP(t *testing.T) {
	m := extract(t, "PDF", makePDF(t, `<rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#">
        <rdf:Description xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:c="http://calibre-ebook.com/xmp-namespace"
          xmlns:si="http://calibre-ebook.com/xmp-namespace-series-index"
          xmlns:xmp="http://ns.adobe.com/xap/1.0/" xmlns:q="http://ns.adobe.com/xmp/Identifier/qual/1.0/">
        <dc:creator>First Last</dc:creator><c:author_sort>Last, First</c:author_sort>
        <c:series rdf:parseType="Resource"><rdf:value>Cycle</rdf:value><si:series_index>2.50</si:series_index></c:series>
        <c:title_sort>Sorted</c:title_sort><c:rating>9</c:rating>
        <xmp:Identifier><rdf:Bag><rdf:li rdf:parseType="Resource"><q:Scheme>ISBN</q:Scheme><rdf:value>001</rdf:value></rdf:li></rdf:Bag></xmp:Identifier>
        </rdf:Description></rdf:RDF>`))
	if m.TitleSort != "Sorted" || m.Rating == nil || *m.Rating != 9 || len(m.Series) != 1 || m.Series[0].Name != "Cycle" ||
		m.Series[0].Position == nil || *m.Series[0].Position != 2.5 || !slices.Equal(m.Authors, []SortableName{{"First Last", "Last, First"}}) ||
		!slices.Equal(m.Identifiers, []Identifier{{"isbn", "001"}}) {
		t.Fatal(m)
	}
}

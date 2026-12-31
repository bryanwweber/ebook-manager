package epub

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

func stagingFile(t *testing.T) *os.File {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "*.epub")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

func TestRewriteModified(t *testing.T) {
	const resource = `<p:meta property="dcterms:modified" refines="#ch">2001-01-02T03:04:05Z</p:meta>`
	const publication = `<p:meta property="dcterms:modified">2000-01-01T00:00:00Z</p:meta>`
	for _, dates := range []string{resource, resource + publication} {
		opf := strings.Replace(packageXML, "</p:metadata>", dates+"</p:metadata>", 1)
		src := inspectionFixture(t, container, opf)
		dst := stagingFile(t)
		start := time.Now().Truncate(time.Second)
		if _, err := Rewrite(t.Context(), bytes.NewReader(src), int64(len(src)), dst, Edit{Title: "New"}); err != nil {
			t.Fatal(err)
		}
		info, err := dst.Stat()
		if err != nil {
			t.Fatal(err)
		}
		z, p, err := openPackage(dst, info.Size())
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range z.File {
			if f.Name == p.PackagePath && f.Method == zip.Store && f.Flags&8 != 0 {
				t.Fatal("stored package has a data descriptor")
			}
		}
		data, err := p.doc.WriteToString()
		if err != nil || !strings.Contains(data, resource) || strings.Count(data, "dcterms:modified") != 2 {
			t.Fatal(err, data)
		}
		var value string
		for _, e := range p.metadata.ChildElements() {
			if attribute(e, "property") == "dcterms:modified" && attribute(e, "refines") == "" {
				value = e.Text()
			}
		}
		stamp, err := time.Parse("2006-01-02T15:04:05Z", value)
		if err != nil || stamp.Before(start) || stamp.After(time.Now()) {
			t.Fatal(value, err)
		}
	}
}

func TestRewriteRejectsUnsafeBooks(t *testing.T) {
	src := inspectionFixture(t, container, packageXML)
	const date = `<p:meta property="dcterms:modified">2000-01-01T00:00:00Z</p:meta>`
	for name, data := range map[string][]byte{
		"signed":              inspectionFixture(t, container, packageXML, "META-INF/signatures.xml"),
		"duplicate timestamp": inspectionFixture(t, container, strings.Replace(packageXML, "</p:metadata>", date+date+"</p:metadata>", 1)),
		"corrupt chapter":     bytes.Replace(src, []byte("Chapter"), []byte("Damaged"), 1),
		"attribute newline":   inspectionFixture(t, container, strings.Replace(packageXML, `id="custom"`, "id=\"custom\" note=\"a\nb\"", 1)),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Rewrite(t.Context(), bytes.NewReader(data), int64(len(data)), stagingFile(t), Edit{Title: "New"}); err == nil {
				t.Fatal("accepted unsafe archive")
			}
		})
	}
	if _, err := Rewrite(t.Context(), bytes.NewReader(src), int64(len(src)), stagingFile(t), Edit{}); err == nil || !strings.Contains(err.Error(), "empty EPUB edit") {
		t.Fatal(err)
	}
	for _, edit := range []Edit{{Title: " Untrimmed"}, {Title: "Bad\x00"}, {Title: "New", TitleSort: "\xff"}, {Title: strings.Repeat("&", maxXML/4)}} {
		if _, err := Rewrite(t.Context(), bytes.NewReader(src), int64(len(src)), stagingFile(t), edit); err == nil {
			t.Fatal("accepted invalid or oversized metadata")
		}
	}
}

func TestRewriteRawEntries(t *testing.T) {
	src := inspectionFixture(t, container, packageXML)
	z, err := zip.NewReader(bytes.NewReader(src), int64(len(src)))
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []bool{false, true} {
		var buf bytes.Buffer
		w := zip.NewWriter(&buf)
		for _, f := range z.File {
			if err := w.Copy(f); err != nil {
				t.Fatal(err)
			}
		}
		h := zip.FileHeader{Name: "D!R!", Method: zip.Store, CompressedSize64: 2, UncompressedSize64: 2}
		if dir {
			h.Method, h.UncompressedSize64 = zip.Deflate, 0
		}
		entry, err := w.CreateRaw(&h)
		if err != nil {
			t.Fatal(err)
		}
		// An empty deflate stream, or two stored bytes with a bad zero CRC.
		if _, err := entry.Write([]byte{3, 0}); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		data := buf.Bytes()
		if dir {
			// archive/zip refuses to write compressed directory payloads.
			data = bytes.ReplaceAll(data, []byte("D!R!"), []byte("OPS/"))
		}
		_, err = Rewrite(t.Context(), bytes.NewReader(data), int64(len(data)), stagingFile(t), Edit{Title: "New"})
		if (err == nil) != dir {
			t.Fatalf("directory %t: %v", dir, err)
		}
	}
}

func TestRewriteProtectsSource(t *testing.T) {
	src := inspectionFixture(t, container, packageXML)
	f := stagingFile(t)
	if _, err := f.Write(src); err != nil {
		t.Fatal(err)
	}
	if _, err := Rewrite(t.Context(), f, int64(len(src)), f, Edit{Title: "New"}); err == nil {
		t.Fatal("allowed in-place write")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Rewrite(ctx, f, int64(len(src)), stagingFile(t), Edit{Title: "New"}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	data, err := io.ReadAll(io.NewSectionReader(f, 0, int64(len(src)+1)))
	if err != nil || !bytes.Equal(data, src) {
		t.Fatal("changed original", err)
	}
}

func TestModifiedVocabulary(t *testing.T) {
	const terms = "terms: http://purl.org/dc/terms/"
	const custom = "dcterms: https://publisher.example/vocab/"
	const old = `<p:meta property="terms:modified">Old</p:meta>`
	const other = `<p:meta property="dcterms:modified">Keep</p:meta>`
	for _, tc := range []struct{ prefix, fields, want string }{
		{terms, old, "terms:modified"},
		{custom + " " + terms, other + old, "terms:modified"},
		{custom + " " + terms, other, "terms:modified"},
		{terms, old + other, ""},
		{custom, other, ""},
	} {
		p := titleFixture(t, "3.0", tc.fields)
		p.doc.Root().CreateAttr("prefix", tc.prefix)
		err := p.setModified(time.Unix(0, 0))
		if tc.want == "" {
			if err == nil {
				t.Error("accepted ambiguous date", tc.prefix)
			}
			continue
		}
		raw, _ := p.doc.WriteToString()
		want := `<p:meta property="` + tc.want + `">1970-01-01T00:00:00Z</p:meta>`
		if err != nil || !strings.Contains(raw, want) || strings.Contains(raw, ">Old<") ||
			strings.Contains(raw, other) != strings.Contains(tc.fields, other) {
			t.Error(err, raw)
		}
	}
}

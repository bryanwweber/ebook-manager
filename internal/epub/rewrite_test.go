package epub

import (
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
		if err := Rewrite(t.Context(), bytes.NewReader(src), int64(len(src)), dst, Edit{Title: "New"}); err != nil {
			t.Fatal(err)
		}
		info, err := dst.Stat()
		if err != nil {
			t.Fatal(err)
		}
		_, p, err := openPackage(dst, info.Size())
		if err != nil {
			t.Fatal(err)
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
	} {
		t.Run(name, func(t *testing.T) {
			if err := Rewrite(t.Context(), bytes.NewReader(data), int64(len(data)), stagingFile(t), Edit{Title: "New"}); err == nil {
				t.Fatal("accepted unsafe archive")
			}
		})
	}
	for _, edit := range []Edit{{}, {Title: "Bad\x00"}, {Title: "New", TitleSort: "\xff"}, {Title: strings.Repeat("&", maxXML/4)}} {
		if err := Rewrite(t.Context(), bytes.NewReader(src), int64(len(src)), stagingFile(t), edit); err == nil {
			t.Fatal("accepted invalid or oversized metadata")
		}
	}
}

func TestRewriteProtectsSource(t *testing.T) {
	src := inspectionFixture(t, container, packageXML)
	f := stagingFile(t)
	if _, err := f.Write(src); err != nil {
		t.Fatal(err)
	}
	if err := Rewrite(t.Context(), f, int64(len(src)), f, Edit{Title: "New"}); err == nil {
		t.Fatal("allowed in-place write")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Rewrite(ctx, f, int64(len(src)), stagingFile(t), Edit{Title: "New"}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	data, err := io.ReadAll(io.NewSectionReader(f, 0, int64(len(src)+1)))
	if err != nil || !bytes.Equal(data, src) {
		t.Fatal("changed original", err)
	}
}

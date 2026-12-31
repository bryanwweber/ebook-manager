package metadata

import (
	"archive/zip"
	"bytes"
	"cmp"
	"io"
	"io/fs"
	"os"
	"reflect"
	"slices"
	"testing"

	"github.com/bryanwweber/ebook-manager/internal/epub"
)

func editableEPUB(t *testing.T, version string) []byte {
	t.Helper()
	return editableEPUBWithSeries(t, version, `<meta name="calibre:series" content="The Arc"/>`)
}

func editableEPUBWithSeries(t *testing.T, version, series string) []byte {
	t.Helper()
	return zipFiles(t, map[string][]byte{
		"mimetype": []byte("application/epub+zip"),
		"META-INF/container.xml": []byte(`<container xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
			<rootfiles><rootfile full-path="OPS/book.opf"/></rootfiles></container>`),
		"OPS/book.opf": []byte(`<package xmlns="http://www.idpf.org/2007/opf" version="` + version + `" unique-identifier="pub">
			<metadata xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:opf="http://www.idpf.org/2007/opf">
				<dc:identifier id="pub">urn:uuid:book</dc:identifier>
				<dc:title xmlns:ext="urn:other" opf:file-as="Old" ext:file-as="Keep">Old</dc:title>
				<dc:creator opf:file-as="Doe, Ada">Ada Doe</dc:creator><dc:language>en</dc:language>
				<dc:publisher>Small Press</dc:publisher>` + series + `
			</metadata>
			<manifest><item id="ch" href="ch.xhtml" media-type="application/xhtml+xml"/></manifest>
			<spine><itemref idref="ch"/></spine></package>`),
		"OPS/ch.xhtml":  []byte("<html><body>Chapter</body></html>"),
		"OPS/image.png": {0, 255, 3, 8},
	})
}

func TestRewriteRoundTrip(t *testing.T) {
	for _, version := range []string{"2.0", "3.0"} {
		t.Run(version, func(t *testing.T) {
			src := editableEPUB(t, version)
			want := extract(t, "epub", src)
			for _, edit := range []epub.Edit{
				{Title: "The Sea & Sky", TitleSort: "Sea & Sky, The"},
				{Title: "L’été <II>", TitleSort: "Été <II>"},
			} {
				dst, err := os.CreateTemp(t.TempDir(), "*.epub")
				if err != nil {
					t.Fatal(err)
				}
				defer dst.Close()
				if _, err := epub.Rewrite(t.Context(), bytes.NewReader(src), int64(len(src)), dst, edit); err != nil {
					t.Fatal(err)
				}
				data, err := io.ReadAll(dst)
				if err != nil {
					t.Fatal(err)
				}
				want.Title, want.TitleSort = edit.Title, edit.TitleSort
				if got := extract(t, "epub", data); !reflect.DeepEqual(got, want) {
					t.Fatalf("got %+v, want %+v", got, want)
				}
				checkArchive(t, src, data, version)
				src = data
			}
		})
	}
}

func checkArchive(t *testing.T, src, data []byte, version string) []byte {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	first := z.File[0]
	offset, err := first.DataOffset()
	if err != nil || first.Name != "mimetype" || first.Method != zip.Store || offset != 38 || len(first.Extra) != 0 {
		t.Fatal("incorrect MIME header", err)
	}
	opf, err := fs.ReadFile(z, "OPS/book.opf")
	if err != nil || !bytes.Contains(opf, []byte(`version="`+version+`"`)) || bytes.Contains(opf, []byte("dcterms:modified")) != (version == "3.0") {
		t.Fatal("unexpected package version or modification date", err)
	}
	raw := func(b []byte) map[string][]byte {
		r, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
		if err != nil {
			t.Fatal(err)
		}
		files := map[string][]byte{}
		for _, f := range r.File {
			if f.Name != "mimetype" && f.Name != "OPS/book.opf" {
				start, err := f.DataOffset()
				if err != nil {
					t.Fatal(err)
				}
				files[f.Name] = b[start : start+int64(f.CompressedSize64)]
			}
		}
		return files
	}
	if !reflect.DeepEqual(raw(src), raw(data)) {
		t.Fatal("changed unrelated compressed data")
	}
	return opf
}

func TestAuthorRoundTrip(t *testing.T) {
	for _, version := range []string{"2.0", "3.0"} {
		t.Run(version, func(t *testing.T) {
			src := editableEPUB(t, version)
			want := extract(t, "epub", src)
			ada := epub.Author{Name: "Ada Doe", Sort: "Doe, Ada"}
			lee := epub.Author{Name: "李 明", Sort: "李, 明"}
			for _, authors := range [][]epub.Author{{lee, ada}, {ada, lee}, {}, {lee}} {
				dst, err := os.CreateTemp(t.TempDir(), "*.epub")
				if err != nil {
					t.Fatal(err)
				}
				defer dst.Close()
				if _, err := epub.Rewrite(t.Context(), bytes.NewReader(src), int64(len(src)), dst, epub.Edit{Authors: authors}); err != nil {
					t.Fatal(err)
				}
				src, err = io.ReadAll(dst)
				if err != nil {
					t.Fatal(err)
				}
				want.Authors = nil
				for _, a := range authors {
					want.Authors = append(want.Authors, SortableName{a.Name, a.Sort})
				}
				if got := extract(t, "epub", src); !reflect.DeepEqual(got, want) {
					t.Fatalf("got %+v, want %+v", got, want)
				}
			}
		})
	}
}

func TestSeriesRoundTrip(t *testing.T) {
	for _, version := range []string{"2.0", "3.0"} {
		t.Run(version, func(t *testing.T) {
			src := editableEPUB(t, version)
			want := extract(t, "epub", src)
			arc := epub.Series{Name: "The Arc", Sort: "Arc, The", Position: "0"}
			both := []epub.Series{arc}
			if version == "3.0" {
				both = append(both, epub.Series{Name: "Saga", Position: "1.5"})
			}
			for _, series := range [][]epub.Series{both, both, {{Name: "The Arc", Position: "1.5"}}, {{Name: "The Arc"}}, {}, {{Name: "New"}}} {
				dst, err := os.CreateTemp(t.TempDir(), "*.epub")
				if err != nil {
					t.Fatal(err)
				}
				defer dst.Close()
				if _, err := epub.Rewrite(t.Context(), bytes.NewReader(src), int64(len(src)), dst, epub.Edit{Series: series}); err != nil {
					t.Fatal(err)
				}
				src, err = io.ReadAll(dst)
				if err != nil {
					t.Fatal(err)
				}
				want.Series = nil
				for _, s := range series {
					sort := ""
					if version == "3.0" {
						sort = cmp.Or(s.Sort, s.Name)
					}
					want.addSeries(s.Name, sort, s.Position)
				}
				if got := extract(t, "epub", src); !reflect.DeepEqual(got, want) {
					t.Fatalf("got %+v, want %+v", got, want)
				}
			}
		})
	}
}

func TestRewriteCombinedEdit(t *testing.T) {
	for _, version := range []string{"2.0", "3.0"} {
		t.Run(version, func(t *testing.T) {
			src := editableEPUB(t, version)
			edit := epub.Edit{
				Title:   "The Sea & Sky",
				Authors: []epub.Author{{Name: "Lee"}, {Original: "Ada Doe", Name: "Ada Day", Sort: "Day, Ada"}},
				Series:  []epub.Series{{Original: "The Arc", Name: "The Cycle", Sort: "Cycle, The", Position: "0"}},
			}
			if version == "3.0" {
				edit.Series = append(edit.Series, epub.Series{Name: "Journal", Position: "1.10"})
			}
			dst, err := os.CreateTemp(t.TempDir(), "*.epub")
			if err != nil {
				t.Fatal(err)
			}
			defer dst.Close()
			if _, err := epub.Rewrite(t.Context(), bytes.NewReader(src), int64(len(src)), dst, edit); err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(dst)
			if err != nil {
				t.Fatal(err)
			}
			opf := checkArchive(t, src, data, version)
			m := extract(t, "epub", data)
			if m.Title != edit.Title || m.TitleSort != edit.Title || !slices.Equal(m.Authors, []SortableName{{"Lee", "Lee"}, {"Ada Day", "Day, Ada"}}) ||
				len(m.Series) != len(edit.Series) || m.Series[0].Name != "The Cycle" || m.Series[0].Position == nil || *m.Series[0].Position != 0 {
				t.Fatal(m)
			}
			if version == "3.0" && !bytes.Contains(opf, []byte(">1.10</meta>")) {
				t.Fatal("lost issue number")
			}
		})
	}
}

func TestRewriteRenameAndReuseSeriesName(t *testing.T) {
	src := editableEPUBWithSeries(t, "3.0", `
		<meta property="belongs-to-collection" id="s">The Arc</meta>
		<meta refines="#s" property="collection-type">series</meta>
		<meta refines="#s" property="group-position">1.10</meta>`)
	dst, err := os.CreateTemp(t.TempDir(), "*.epub")
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	edit := epub.Edit{Series: []epub.Series{
		{Original: "The Arc", Name: "New Arc", Position: "1.1"},
		{Name: "The Arc", Position: "1.1"},
	}}
	if _, err := epub.Rewrite(t.Context(), bytes.NewReader(src), int64(len(src)), dst, edit); err != nil {
		t.Fatal(err)
	}
	stat, err := dst.Stat()
	if err != nil {
		t.Fatal(err)
	}
	got, err := extractEPUB(dst, stat.Size())
	if err != nil || len(got.Series) != 2 || got.Series[0].Name != "New Arc" || got.Series[0].PositionText != "1.10" || got.Series[1].Name != "The Arc" || got.Series[1].PositionText != "1.1" {
		t.Fatal(got.Series, err)
	}
}

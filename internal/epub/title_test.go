package epub

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
)

func titleFixture(t *testing.T, version, fields string) *packageDocument {
	t.Helper()
	opf := strings.Replace(packageXML, "3.0", version, 1)
	opf = strings.Replace(opf, "<d:title>Title</d:title>", fields, 1)
	src := inspectionFixture(t, container, opf)
	z, err := zip.NewReader(bytes.NewReader(src), int64(len(src)))
	if err != nil {
		t.Fatal(err)
	}
	p, err := inspectPackage(z)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSetTitlePreservesOtherFields(t *testing.T) {
	const other = `<d:publisher xml:lang="fr">Press</d:publisher>
		<d:creator p:role="aut" p:file-as="Doe, Ada">Ada Doe</d:creator>
		<d:contributor p:role="trl">Translator</d:contributor>
		<p:meta name="calibre:title_sort" content="Old sort"/>`
	const titles = `<d:title id="sub">Subtitle</d:title>
		<p:meta refines="#sub" property="title-type">subtitle</p:meta>
		<p:meta refines="#main" property="file-as">Old sort</p:meta>
		<d:title id="main" xml:lang="en">Original</d:title>
		<p:meta refines="#main" property="title-type">main</p:meta>
		<p:link rel="record" href="info.xml" media-type="application/xml"/>`
	for _, tc := range []struct{ version, fields string }{
		{"3.0", titles + other},
		{"2.0", `<d:title p:file-as="Old sort" ext:file-as="Keep">Original</d:title>` + other},
		{"2.0", `<d:title file-as="Old sort">Original</d:title>` + other},
	} {
		t.Run(tc.version, func(t *testing.T) {
			p := titleFixture(t, tc.version, tc.fields)
			before, err := p.doc.WriteToString()
			if err != nil {
				t.Fatal(err)
			}
			want := strings.NewReplacer("Original", "The Sea &amp; Sky", "Old sort", "Sea &amp; Sky, The").Replace(before)
			for range 2 {
				if err := p.setTitle("The Sea & Sky", "Sea & Sky, The"); err != nil {
					t.Fatal(err)
				}
				if got, err := p.doc.WriteToString(); err != nil || got != want {
					t.Fatalf("unexpected package after edit: %v\n%s", err, got)
				}
			}
		})
	}
}

func TestAddTitleSort(t *testing.T) {
	for _, tc := range []struct{ version, fields, expected string }{
		{"3.0", `<d:title>Old</d:title><ext:other id="title"/><p:meta refines="#title-2" property="file-as">Prior</p:meta>`, `<p:meta refines="#title-3" property="file-as">New</p:meta>`},
		{"2.0", "", `<p:meta name="calibre:title_sort" content="New"/>`},
	} {
		p := titleFixture(t, tc.version, tc.fields)
		for range 2 {
			if err := p.setTitle("New", ""); err != nil {
				t.Fatal(err)
			}
		}
		out, err := p.doc.WriteToString()
		if err != nil || strings.Count(out, tc.expected) != 1 {
			t.Fatalf("missing or duplicate sort: %v\n%s", err, out)
		}
		src := inspectionFixture(t, container, out)
		if info, err := Inspect(bytes.NewReader(src), int64(len(src))); err != nil || info != p.Info {
			t.Fatal(info, err)
		}
	}
}

func TestRejectAmbiguousTitle(t *testing.T) {
	for _, fields := range []string{
		`<d:title id="t">A</d:title><p:meta refines="#%ZZ" property="file-as">Old</p:meta>`,
		`<d:title id="t">A</d:title><p:meta refines="#t" property="file-as">A</p:meta>
		<p:meta refines="text.opf#%74" property="file-as">B</p:meta>`,
		`<title>Legacy</title>`,
		`<d:title>A</d:title><meta name="calibre:title_sort" content="Legacy"/>`,
		`<d:title>A</d:title><d:title>B</d:title>`,
		`<d:title id="a">A</d:title><d:title id="b">B</d:title>
		<p:meta property="title-type" refines="#a">main</p:meta>
		<p:meta property="title-type" refines="#b">main</p:meta>`,
		`<d:title>A<!--keep-->B</d:title>`,
		`<d:title id="a">A</d:title><p:meta property="title-type" refines="#a">subtitle</p:meta>`,
	} {
		p := titleFixture(t, "3.0", fields)
		before, _ := p.doc.WriteToString()
		if err := p.setTitle("New", ""); err != errAmbiguousTitle {
			t.Fatal(fields, err)
		}
		if got, _ := p.doc.WriteToString(); got != before {
			t.Fatal("changed ambiguous title")
		}
	}
}

func TestEquivalentTitleReferences(t *testing.T) {
	const fields = `<d:title id="t">Book</d:title><p:meta refines="text.opf#t" property="file-as">Old</p:meta>`
	for _, ref := range []string{"text.opf#t", "#%74", "./text%2Eopf#%74"} {
		p := titleFixture(t, "3.0", strings.Replace(fields, "text.opf#t", ref, 1))
		if err := p.setTitle("Book", "New"); err != nil {
			t.Fatal(err)
		}
		out, _ := p.doc.WriteToString()
		if !strings.Contains(out, `refines="`+ref+`" property="file-as">New</p:meta>`) || strings.Count(out, "file-as") != 1 {
			t.Error(out)
		}
	}
}

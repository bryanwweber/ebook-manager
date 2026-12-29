package epub

import (
	"strings"
	"testing"
)

func TestAuthorIdentity(t *testing.T) {
	const linked = `<p:meta refines="#a" property="alternate-script" xml:lang="ja">原文</p:meta>`
	const other = `<d:creator p:role="ill">Artist</d:creator><d:contributor p:role="trl">Translator</d:contributor>`
	p := titleFixture(t, "3.0", `<d:creator id="a" ext:key="keep">A</d:creator>`+other+linked+
		`<d:contributor id="b">B</d:contributor>
		<p:meta refines="#b" property="role" scheme="marc:relators">aut</p:meta>
		<p:meta refines="text.opf#%62" property="file-as">Old</p:meta>
		<p:meta name="calibre:author_sort" content="Old"/>
		<p:meta refines="#author" property="file-as">Unrelated</p:meta>`)
	if err := p.setAuthors([]Author{{Name: "B", Sort: "Bee"}, {Name: "Alice", Original: "A"}, {Name: "C"}}); err != nil {
		t.Fatal(err)
	}
	out, _ := p.doc.WriteToString()
	for _, want := range []string{other, linked, `<d:contributor id="b">B</d:contributor>` + other + linked + `<d:creator id="a" ext:key="keep">Alice</d:creator>`,
		`refines="text.opf#%62" property="file-as">Bee`, `refines="#a" property="file-as">Alice`,
		`refines="#author-2" property="file-as">C`, `content="Bee &amp; Alice &amp; C"`} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s in %s", want, out)
		}
	}
	if err := p.setAuthors([]Author{{Name: "Alice"}}); err != nil {
		t.Fatal(err)
	}
	out, _ = p.doc.WriteToString()
	if strings.Contains(out, `refines="#b"`) || strings.Contains(out, "text.opf#%62") || !strings.Contains(out, linked) {
		t.Fatal(out)
	}
}

func TestUnsafeAuthors(t *testing.T) {
	for _, fields := range []string{
		`<p:meta name="calibre:author_sort" content="A"/><p:meta name="calibre:author_sort" content="B"/>`,
		`<p:meta name="calibre:author_sort" content="A" ext:key="keep"/>`,
		`<p:meta name="calibre:author_sort" content="A">Keep</p:meta>`,
		`<d:creator>A</d:creator><d:creator>A</d:creator>`,
		`<d:creator>A<!--keep--></d:creator>`,
		`<d:creator id="a" p:role="trl">A</d:creator><p:meta refines="#a" property="role">aut</p:meta>`,
		`<d:creator id="a">A</d:creator><p:meta refines="#a" property="display-seq">2</p:meta>`,
		`<d:creator id="a">A</d:creator><p:link refines="#a" href="people.xml"/>`,
		`<d:creator ext:other="Keep">A</d:creator>`,
		`<d:creator id="a">A</d:creator><p:meta id="ref" refines="#a" property="file-as">A</p:meta>`,
	} {
		p := titleFixture(t, "3.0", fields)
		before, _ := p.doc.WriteToString()
		if err := p.setAuthors([]Author{}); err == nil {
			t.Error(fields)
		}
		if after, _ := p.doc.WriteToString(); before != after {
			t.Fatal("mutated rejected edit")
		}
	}
	for _, authors := range [][]Author{{{Name: " "}}, {{Name: "A", Sort: "\x00"}}, {{Name: "A"}, {Name: "A"}}, {{Name: "A", Original: "Missing"}}} {
		if err := titleFixture(t, "2.0", "").setAuthors(authors); err == nil {
			t.Error(authors)
		}
	}
}

func TestAuthorSortKeepsCreatorOrder(t *testing.T) {
	const people = `<d:contributor p:role="aut">A</d:contributor><d:creator p:role="ill">Artist</d:creator><d:creator>B</d:creator>`
	p := titleFixture(t, "2.0", people)
	if err := p.setAuthors([]Author{{Name: "A", Sort: "First"}, {Name: "B", Sort: "Second"}}); err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, e := range p.metadata.ChildElements() {
		if e.Tag == "contributor" || e.Tag == "creator" {
			order = append(order, e.Text())
		}
	}
	if strings.Join(order, ",") != "A,Artist,B" {
		t.Fatal(order)
	}
}

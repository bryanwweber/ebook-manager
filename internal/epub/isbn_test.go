package epub

import (
	"strings"
	"testing"
)

func TestNormalizeISBN(t *testing.T) {
	for _, s := range []string{"0-306-40615-2", "0 8044 2957 x", "9780306406157"} {
		if _, ok := NormalizeISBN(s); !ok {
			t.Error(s)
		}
	}
	for _, s := range []string{"", "9780306406158", "1234567890128", "X306406152", "0306406151", "978030640615X"} {
		if _, ok := NormalizeISBN(s); ok {
			t.Error(s)
		}
	}
}

func TestISBNTarget(t *testing.T) {
	const old = "0306406152"
	const next = "9780306406157"
	const ref = `<p:meta refines="#n" property="identifier-type" scheme="onix:codelist5">02</p:meta>`
	const number = `<d:identifier id="n">0306406152</d:identifier>`
	for _, tc := range []struct{ version, field string }{
		{"2.0", `<d:identifier id="n" p:scheme="ISBN">0306406152</d:identifier>`},
		{"3.0", number + ref},
	} {
		p := titleFixture(t, tc.version, tc.field)
		if err := p.editISBNs([]string{old, next}, true); err != nil {
			t.Fatal(err)
		}
		xml, _ := p.doc.WriteToString()
		if !strings.Contains(xml, "urn:isbn:"+next) || !strings.Contains(xml, tc.field) {
			t.Fatal(xml)
		}
		if err := p.editISBNs([]string{next}, true); err != nil {
			t.Fatal(err)
		}
		xml, _ = p.doc.WriteToString()
		if strings.Contains(xml, old) || strings.Contains(xml, "#n") || !strings.Contains(xml, "9780000000002") {
			t.Fatal(xml)
		}
	}
	p := titleFixture(t, "3.0", number+ref+`<p:link refines="#n"/>`)
	if err := p.editISBNs([]string{next}, true); err == nil {
		t.Fatal("removed linked ISBN")
	}
}

func TestPackageISBN(t *testing.T) {
	const primary = `<d:identifier id="n">urn:isbn:0306406152</d:identifier>`
	p := titleFixture(t, "3.0", primary)
	p.doc.Root().CreateAttr("unique-identifier", "n")
	for _, values := range [][]string{{"0306406152", "9780306406157"}, {"9780306406157"}, {}} {
		if err := p.editISBNs(values, true); err != nil {
			t.Fatal(err)
		}
		xml, _ := p.doc.WriteToString()
		if !strings.Contains(xml, primary) || strings.Count(xml, "urn:isbn:") != 1+len(values) {
			t.Fatal(xml)
		}
	}
}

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
		if err := p.setISBN(ISBNChange{old, next}); err != nil {
			t.Fatal(err)
		}
		xml, _ := p.doc.WriteToString()
		if !strings.Contains(xml, next) || strings.Contains(xml, old) || tc.version == "3.0" && !strings.Contains(xml, ">15</p:meta>") {
			t.Fatal(xml)
		}
		if err := p.setISBN(ISBNChange{Before: next}); err != nil {
			t.Fatal(err)
		}
		xml, _ = p.doc.WriteToString()
		if strings.Contains(xml, next) || strings.Contains(xml, "#n") || !strings.Contains(xml, "9780000000002") {
			t.Fatal(xml)
		}
	}
	for _, fields := range []string{number + ref + ref, number + ref + `<p:link refines="#n"/>`, number + ref + `<d:identifier>urn:isbn:0306406152</d:identifier>`} {
		p := titleFixture(t, "3.0", fields)
		if err := p.setISBN(ISBNChange{old, next}); err == nil {
			t.Fatal(fields)
		}
	}
	p := titleFixture(t, "3.0", number+ref)
	p.doc.Root().CreateAttr("unique-identifier", "n")
	if err := p.setISBN(ISBNChange{old, next}); err == nil {
		t.Fatal("replaced package identifier")
	}
}

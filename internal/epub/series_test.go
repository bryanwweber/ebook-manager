package epub

import (
	"strings"
	"testing"
)

func TestDecimalPosition(t *testing.T) {
	for input, want := range map[string]string{" ": "", "0": "0", "01.200": "1.2", " 12 ": "12", "0.005": "0.005"} {
		if got, ok := VolumePosition("2.0", input); !ok || got != want {
			t.Errorf("%q got %q, %t", input, got, ok)
		}
	}
	for _, input := range []string{"NaN", "-1", "+Inf", "2.3.4", "1e2", "1.", "9007199254740993", "1.00000000000000001"} {
		if _, ok := VolumePosition("2.0", input); ok {
			t.Errorf("accepted %q", input)
		}
	}
}

const arc = `<p:meta property="belongs-to-collection" id="s">The Arc</p:meta>
<p:meta refines="#s" property="collection-type">series</p:meta>`

func TestSeriesPreservesCollections(t *testing.T) {
	const other = `<p:meta property="belongs-to-collection" id="set">Shelf</p:meta>
<p:meta property="collection-type" refines="#set">set</p:meta>
<p:meta property="group-position" refines="#set">1.2.3</p:meta>`
	const linked = `<p:meta refines="#s" property="dcterms:identifier">keep</p:meta>`
	const position = `<p:meta refines="text.opf#%73" property="group-position">1.10</p:meta>`
	p := titleFixture(t, "3.0", arc+linked+other+position+
		`<p:meta name="calibre:series" content="The Arc"/>
		<p:meta refines="#series" property="group-position">4</p:meta>`)
	if err := p.setSeries([]Series{{Name: "Second"}, {Name: "The Story", Original: "The Arc", Sort: "Story, The", Position: "1.1"}}); err != nil {
		t.Fatal(err)
	}
	out, _ := p.doc.WriteToString()
	for _, want := range []string{linked, other, position, `id="s">The Story`, `id="series-2">Second`, `refines="#s" property="file-as">Story, The`, `name="calibre:series" content="The Story"`} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s in %s", want, out)
		}
	}
}

func TestRejectUnsafeSeries(t *testing.T) {
	const legacy = `<p:meta name="calibre:series" content="The Arc"/>`
	const index = `<p:meta name="calibre:series_index" content="9"/>`
	for _, tc := range []struct {
		version, fields string
		values          []Series
	}{
		{"3.0", arc + legacy + index, []Series{{Name: "The Arc"}}},
		{"3.0", arc + `<p:meta name="calibre:series" content="Other"/>`, []Series{{Name: "The Arc"}}},
		{"2.0", legacy + `<p:meta name="calibre:series_index" content="9007199254740993"/>`, nil},
		{"2.0", legacy + `<p:meta name="calibre:series_index" content="5.7.2"/>`, nil},
		{"2.0", "", []Series{{Name: "A"}, {Name: "B"}}},
		{"2.0", `<p:meta name="calibre:series" content="A" ext:key="keep"/>`, nil},
		{"3.0", arc + `<p:link refines="#s" href="keep"/>`, nil},
		{"3.0", arc + `<p:link refines="#s" href="keep"/>`, []Series{{Name: "The Arc", New: true}}},
		{"3.0", arc + `<p:meta refines="#s" id="n" property="group-position">2</p:meta>`, []Series{{Name: "The Arc"}}},
		{"3.0", arc + `<p:meta refines="#s" property="collection-type">set</p:meta>`, nil},
		{"3.0", arc + `<p:meta refines="#s" property="group-position">1.2.3</p:meta>`, nil},
		{"3.0", arc, []Series{{Name: "A", Original: "missing"}}},
		{"3.0", arc, []Series{{Name: "A"}, {Name: "A"}}},
		{"3.0", "", []Series{{Name: "A", Position: "9007199254740993"}}},
		{"3.0", "", []Series{{Name: "A", Position: "4294967296"}}},
		{"3.0", "", []Series{{Name: "A", Sort: "\x00"}}},
	} {
		p := titleFixture(t, tc.version, tc.fields)
		before, _ := p.doc.WriteToString()
		if err := p.setSeries(tc.values); err == nil {
			t.Error("accepted", tc)
		}
		if after, _ := p.doc.WriteToString(); before != after {
			t.Fatal("changed rejected edit")
		}
	}
}

func TestNewIssuePosition(t *testing.T) {
	p := titleFixture(t, "3.0", arc)
	if err := p.setSeries([]Series{{Name: "The Arc", Position: "1.10"}}); err != nil {
		t.Fatal(err)
	}
	out, _ := p.doc.WriteToString()
	if !strings.Contains(out, `property="group-position">1.10</p:meta>`) {
		t.Fatal(out)
	}
}

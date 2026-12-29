package metadata

import (
	"bytes"
	"errors"
	"io"
	"os"
	"slices"
	"testing"

	"github.com/bryanwweber/ebook-manager/internal/epub"
)

func TestStageCombinedEdit(t *testing.T) {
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
			if err := StageEPUB(t.Context(), bytes.NewReader(src), int64(len(src)), dst, edit); err != nil {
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

// Valid XML can still produce different catalog metadata after trimming.
func TestStageRejectsLossyTitle(t *testing.T) {
	src := editableEPUB(t, "3.0")
	dst, err := os.CreateTemp(t.TempDir(), "*.epub")
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	err = StageEPUB(t.Context(), bytes.NewReader(src), int64(len(src)), dst, epub.Edit{Title: " Untrimmed"})
	if !errors.Is(err, errRoundTrip) {
		t.Fatal(err)
	}
}

func TestVerifyCatalogChanges(t *testing.T) {
	before := epubMetadata{Metadata: Metadata{Publisher: "Press", Cover: []byte("cover"), Identifiers: []Identifier{{"uuid", "id"}}},
		positions: map[string]string{"Journal": "1.10"}}
	edit := epub.Edit{Authors: []epub.Author{{Name: "A"}, {Name: "B"}}, Series: []epub.Series{{Name: "Arc", Position: "0"}, {Name: "Journal", Position: "1.1"}}}
	for name, change := range map[string]func(*epubMetadata){
		"publisher":    func(m *epubMetadata) { m.Publisher = "other" },
		"cover":        func(m *epubMetadata) { m.Cover = nil },
		"identifier":   func(m *epubMetadata) { m.Identifiers = nil },
		"author order": func(m *epubMetadata) { slices.Reverse(m.Authors) },
		"sort":         func(m *epubMetadata) { m.Authors[0].Sort = "other" },
		"missing zero": func(m *epubMetadata) { m.Series[1].Position = nil },
		"issue":        func(m *epubMetadata) { m.positions["Journal"] = "1.1" },
	} {
		t.Run(name, func(t *testing.T) {
			after := epubMetadata{Metadata: before.Metadata, positions: map[string]string{"Journal": "1.10", "Arc": "0"}}
			after.Authors = []SortableName{{"A", "A"}, {"B", "B"}}
			after.addSeries("Journal", "Journal", "1.10")
			after.addSeries("Arc", "Arc", "0")
			if !matchesEdit(before, after, "3.0", edit) {
				t.Fatal("rejected equivalent series order")
			}
			change(&after)
			if matchesEdit(before, after, "3.0", edit) {
				t.Fatal("accepted changed metadata")
			}
		})
	}
}

func TestStageRenameAndReuseSeriesName(t *testing.T) {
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
	if err := StageEPUB(t.Context(), bytes.NewReader(src), int64(len(src)), dst, edit); err != nil {
		t.Fatal(err)
	}
	stat, err := dst.Stat()
	if err != nil {
		t.Fatal(err)
	}
	got, err := readEPUB(dst, stat.Size())
	if err != nil || got.positions["New Arc"] != "1.10" || got.positions["The Arc"] != "1.1" {
		t.Fatal(got.positions, err)
	}
}

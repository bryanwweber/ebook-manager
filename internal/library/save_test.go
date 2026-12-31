package library

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/bryanwweber/ebook-manager/internal/epub"
	"github.com/bryanwweber/ebook-manager/internal/metadata"
)

func saveReviewed(db *DB, ctx context.Context, root *os.Root, p EditPreview) error {
	f, file, err := db.OpenDownload(ctx, root, p.Before.File.ID)
	if err != nil {
		return err
	}
	defer f.Close()
	source, err := epub.Open(f, file.File.Size)
	if err != nil {
		return err
	}
	return db.SaveEPUB(ctx, root, p, source)
}

func savedBook(t *testing.T, db *DB, root *os.Root, id, version string) (EditDraft, metadata.Metadata) {
	t.Helper()
	ctx := t.Context()
	b, err := db.Editable(ctx, id)
	checkRecovery(t, err)
	f, download, err := db.OpenDownload(ctx, root, b.File.ID)
	checkRecovery(t, err)
	defer f.Close()
	data, err := io.ReadAll(f)
	checkRecovery(t, err)
	if int64(len(data)) != b.File.Size || download.Title != b.Draft.Title || download.SHA256 != fmt.Sprintf("%x", sha256.Sum256(data)) || download.SHA256 != b.SHA256 {
		t.Fatal("download differs from catalog")
	}
	info, err := epub.Inspect(f, b.File.Size)
	checkRecovery(t, err)
	if info.Version != version {
		t.Fatal(info)
	}
	m, err := metadata.Extract(f, b.File.Size, "EPUB")
	checkRecovery(t, err)
	checkStages(t, db, 0)
	files, err := os.ReadDir(root.Name() + "/receipt")
	checkRecovery(t, err)
	if len(files) != 1 {
		t.Fatal(files)
	}
	return b.Draft, m
}

func TestSaveEPUB(t *testing.T) {
	for _, version := range []string{"2.0", "3.0"} {
		t.Run(version, func(t *testing.T) {
			ctx := t.Context()
			db, root, id, src := editableArchive(t, targetPath, version)
			b, err := db.Editable(ctx, id)
			checkRecovery(t, err)
			old, _, err := db.OpenDownload(ctx, root, b.File.ID)
			checkRecovery(t, err)
			defer old.Close()
			d := b.Draft
			d.Title, d.TitleSort = "The Sea", "Sea, The"
			d.Authors = []Selection{{SortableName: metadata.SortableName{Name: "Jo Day", Sort: "Day, Jo"}}, {SortableName: metadata.SortableName{Name: "Ada Lee", Sort: "Lee, Ada"}}}
			d.Series = []SeriesSelection{{Selection: Selection{SortableName: metadata.SortableName{Name: "Journal", Sort: "Journal"}}, Position: "1.10"}}
			if version == "3.0" {
				d.Series = append(d.Series, SeriesSelection{Selection: Selection{ID: 1, SortableName: metadata.SortableName{Name: "Arc", Sort: "Arc"}}, Position: "1.1"})
			}
			p, err := db.PreviewEdit(ctx, id, d, version)
			checkRecovery(t, err)
			checkRecovery(t, saveReviewed(db, ctx, root, p))
			if err := saveReviewed(db, ctx, root, p); !errors.Is(err, ErrEditConflict) {
				t.Fatal(err)
			}
			previous, err := io.ReadAll(old)
			checkRecovery(t, err)
			original, err := io.ReadAll(src)
			checkRecovery(t, err)
			if !bytes.Equal(previous, original) {
				t.Fatal("open download changed")
			}
			d, m := savedBook(t, db, root, id, version)
			if d.Revision != 1 || m.Title != "The Sea" || m.TitleSort != "Sea, The" || len(m.Authors) != 2 || m.Authors[0] != d.Authors[0].SortableName || m.Authors[1] != d.Authors[1].SortableName {
				t.Fatal(m)
			}
			slices.Reverse(d.Authors)
			d.Authors[0].Name, d.Authors[0].Rename = "Ada Lin", true
			if version == "3.0" {
				// The package and catalog list these memberships in opposite orders.
				if d.Series[1].Name != "Journal" || d.Series[1].Position != "1.10" || m.Series[0].Name != "Journal" || m.Series[0].PositionText != "1.10" {
					t.Fatal(d.Series, m.Series)
				}
				d.Series[0].Position = "1.10"
				d.Series[1].Position = "1.1"
			}
			p, err = db.PreviewEdit(ctx, id, d, version)
			checkRecovery(t, err)
			checkRecovery(t, saveReviewed(db, ctx, root, p))
			d, m = savedBook(t, db, root, id, version)
			if m.Authors[0].Name != "Ada Lin" || m.Authors[1].Name != "Jo Day" || d.Revision != 2 {
				t.Fatal(m)
			}
			if version == "3.0" && (m.Series[0].PositionText != "1.1" || m.Series[1].PositionText != "1.10" || d.Series[1].Position != "1.1" || d.Series[0].Position != "1.10") {
				t.Fatal(d.Series, m.Series)
			}
			d.Series, d.Authors = nil, nil
			p, err = db.PreviewEdit(ctx, id, d, version)
			checkRecovery(t, err)
			checkRecovery(t, saveReviewed(db, ctx, root, p))
			d, m = savedBook(t, db, root, id, version)
			if len(m.Series)+len(m.Authors)+len(d.Series)+len(d.Authors) != 0 {
				t.Fatal(d, m)
			}
		})
	}
}

func TestSaveFailure(t *testing.T) {
	for _, step := range []string{"rollback", "cleanup", "changed source"} {
		t.Run(step, func(t *testing.T) {
			ctx := t.Context()
			db, root, id, _ := editableArchive(t, targetPath, "3.0")
			p, err := db.PreviewEdit(ctx, id, EditDraft{Title: "New"}, "3.0")
			checkRecovery(t, err)
			data, err := root.ReadFile(targetPath)
			checkRecovery(t, err)
			switch step {
			case "rollback":
				_, err = db.Exec(`CREATE TRIGGER fail BEFORE UPDATE ON files BEGIN SELECT RAISE(ABORT,'fail'); END`)
			case "cleanup":
				_, err = db.Exec(`CREATE TRIGGER fail BEFORE DELETE ON pending_epub_edits BEGIN SELECT RAISE(ABORT,'fail'); END`)
			case "changed source":
				data[10] ^= 1 // local ZIP timestamp, still a readable archive
				err = root.WriteFile(targetPath, data, 0600)
			}
			checkRecovery(t, err)
			err = saveReviewed(db, ctx, root, p)
			if err == nil {
				t.Fatal("expected failure")
			}
			if step == "changed source" && !errors.Is(err, ErrEditConflict) {
				t.Fatal(err)
			}
			if step == "cleanup" {
				checkStages(t, db, 0)
				if !errors.Is(err, ErrPublicationPending) {
					t.Fatal(err)
				}
				if _, _, err := db.OpenDownload(ctx, root, p.Before.File.ID); !errors.Is(err, sql.ErrNoRows) {
					t.Fatal(err)
				}
				_, err = db.Exec("DROP TRIGGER fail")
				checkRecovery(t, err)
				checkRecovery(t, db.RecoverEPUBEdits(ctx, root))
				d, m := savedBook(t, db, root, id, "3.0")
				if d.Revision != 1 || m.Title != "New" {
					t.Fatal(d, m)
				}
				return
			}
			got, err := root.ReadFile(targetPath)
			checkRecovery(t, err)
			checkStages(t, db, 0)
			files, err := os.ReadDir(root.Name() + "/receipt")
			checkRecovery(t, err)
			b, err := db.Editable(ctx, id)
			checkRecovery(t, err)
			if len(files) != 1 || !bytes.Equal(data, got) || b.Draft.Revision != 0 {
				t.Fatal(files, b)
			}
		})
	}
}

func TestCompetingSaves(t *testing.T) {
	ctx := t.Context()
	db, root, id, _ := editableArchive(t, targetPath, "3.0")
	p, err := db.PreviewEdit(ctx, id, EditDraft{Title: "Changed"}, "3.0")
	checkRecovery(t, err)
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- saveReviewed(db, ctx, root, p) }()
	}
	first, second := <-results, <-results
	if first == nil {
		first, second = second, first
	}
	if !errors.Is(first, ErrEditConflict) || second != nil {
		t.Fatal(first, second)
	}
	d, m := savedBook(t, db, root, id, "3.0")
	if d.Revision != 1 || m.Title != "Changed" {
		t.Fatal(d, m)
	}
}

func TestUnrelatedEditPreservesImportedIndex(t *testing.T) {
	ctx := t.Context()
	db, id := editCatalog(t)
	_, err := db.Exec("UPDATE book_series SET position_text='1.50'")
	checkRecovery(t, err)
	b, err := db.Editable(ctx, id)
	checkRecovery(t, err)
	b.Draft.Title = "New title"
	p, err := db.PreviewEdit(ctx, id, b.Draft, "2.0")
	checkRecovery(t, err)
	if !slices.Equal(p.Changed, []string{"title"}) {
		t.Fatal(p.Changed)
	}
}

func TestSaveRefusesCollapsedLists(t *testing.T) {
	ctx := t.Context()
	db, root, id, _ := editableArchive(t, targetPath, "3.0", `
		<dc:creator>Jane Doe</dc:creator><dc:creator>JANE DOE</dc:creator>
		<meta property="belongs-to-collection" id="a">Arc</meta>
		<meta property="collection-type" refines="#a">series</meta>
		<meta property="group-position" refines="#a">1.10</meta>
		<meta property="belongs-to-collection" id="b">ARC</meta>
		<meta property="collection-type" refines="#b">series</meta>
		<meta property="group-position" refines="#b">5</meta>`)
	for _, field := range []string{"authors", "series", "title"} {
		d, _ := savedBook(t, db, root, id, "3.0")
		switch field {
		case "authors":
			d.Authors = nil
		case "series":
			d.Series[0].Position = "2"
		case "title":
			d.Title = "Still safe"
		}
		p, err := db.PreviewEdit(ctx, id, d, "3.0")
		checkRecovery(t, err)
		err = saveReviewed(db, ctx, root, p)
		if field == "title" {
			checkRecovery(t, err)
		} else if !errors.Is(err, errIncompleteList) {
			t.Fatal(field, err)
		}
	}
	d, m := savedBook(t, db, root, id, "3.0")
	if d.Revision != 1 || len(m.Authors) != 2 || len(m.Series) != 2 || m.Series[1].PositionText != "5" {
		t.Fatal(d, m)
	}
}

func TestSaveSeriesSort(t *testing.T) {
	for _, version := range []string{"2.0", "3.0"} {
		t.Run(version, func(t *testing.T) {
			ctx := t.Context()
			db, root, id, _ := editableArchive(t, targetPath, version)
			d := EditDraft{Title: "Book", TitleSort: "Book", Series: []SeriesSelection{{Selection: Selection{SortableName: metadata.SortableName{Name: "Journal"}}, Position: "1.10"}}}
			p, err := db.PreviewEdit(ctx, id, d, version)
			checkRecovery(t, err)
			checkRecovery(t, saveReviewed(db, ctx, root, p))
			old, err := root.Stat(targetPath)
			checkRecovery(t, err)
			_, err = db.Exec("UPDATE book_series SET position_text=NULL")
			checkRecovery(t, err)
			d, _ = savedBook(t, db, root, id, version)
			d.Series[0].Sort = "New sort"
			d.Series[0].Rename = true
			p, err = db.PreviewEdit(ctx, id, d, version)
			checkRecovery(t, err)
			checkRecovery(t, saveReviewed(db, ctx, root, p))
			d, m := savedBook(t, db, root, id, version)
			if d.Revision != 2 || d.Series[0].Sort != "New sort" || p.After.Series[0].Position != "1.1" {
				t.Fatal(d, p)
			}
			if version == "2.0" {
				now, err := root.Stat(targetPath)
				checkRecovery(t, err)
				if !os.SameFile(old, now) {
					t.Fatal("catalog-only edit replaced file")
				}
			} else if d.Series[0].Position != "1.10" || m.Series[0].PositionText != "1.10" {
				t.Fatal(d, m)
			}
		})
	}
}

func TestImportSerializesWritesButAllowsDownloads(t *testing.T) {
	ctx := t.Context()
	db, root, id, _ := editableArchive(t, targetPath, "3.0")
	p, err := db.PreviewEdit(ctx, id, EditDraft{Title: "Changed"}, "3.0")
	checkRecovery(t, err)
	imp, err := db.BeginImport(ctx)
	checkRecovery(t, err)
	defer imp.Close()
	f, _, err := db.OpenDownload(ctx, root, p.Before.File.ID)
	checkRecovery(t, err)
	checkRecovery(t, f.Close())

	// A canceled request must leave no stage and must not run later.
	wait, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if err := saveReviewed(db, wait, root, p); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	checkStages(t, db, 0)
	imp.Close()
	checkRecovery(t, saveReviewed(db, ctx, root, p))
	d, _ := savedBook(t, db, root, id, "3.0")
	if d.Revision != 1 || d.Title != "Changed" {
		t.Fatal(d)
	}
}

func TestSameNameAuthorIdentities(t *testing.T) {
	const linked = `<dc:creator id="a">Ada</dc:creator><meta refines="#a" property="alternate-script" xml:lang="ja">原文</meta>`
	ctx := t.Context()
	for _, first := range []bool{false, true} {
		db, root, id, _ := editableArchive(t, targetPath, "3.0", linked)
		b, err := db.Editable(ctx, id)
		checkRecovery(t, err)
		corrected := b.Draft.Authors[0]
		corrected.Name, corrected.Rename = "Ada Lovelace", true
		fresh := Selection{SortableName: metadata.SortableName{Name: "Ada"}}
		d := b.Draft
		d.Authors = []Selection{fresh}
		p, err := db.PreviewEdit(ctx, id, d, "3.0")
		checkRecovery(t, err)
		if err = saveReviewed(db, ctx, root, p); err == nil {
			t.Fatal("transferred a linked credit to another author")
		}
		d.Authors = []Selection{fresh, corrected}
		if !first {
			slices.Reverse(d.Authors)
		}
		p, err = db.PreviewEdit(ctx, id, d, "3.0")
		checkRecovery(t, err)
		checkRecovery(t, saveReviewed(db, ctx, root, p))
		got, m := savedBook(t, db, root, id, "3.0")
		for i, a := range d.Authors {
			if m.Authors[i].Name != a.Name || (got.Authors[i].ID == corrected.ID) != a.Rename {
				t.Fatal(first, got, m)
			}
		}
	}
}

package library

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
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
	if file.SHA256 != p.Before.SHA256 {
		return ErrEditConflict
	}
	if err := p.Reconcile(source); err != nil {
		return err
	}
	return db.SaveEPUB(ctx, root, p, source)
}

func savedBook(t *testing.T, db *DB, root *os.Root, id, version string) (EditDraft, metadata.Metadata) {
	t.Helper()
	ctx := t.Context()
	b, err := db.Editable(ctx, id)
	checkSave(t, err)
	f, download, err := db.OpenDownload(ctx, root, b.File.ID)
	checkSave(t, err)
	defer f.Close()
	data, err := io.ReadAll(f)
	checkSave(t, err)
	if int64(len(data)) != b.File.Size || download.Title != b.Draft.Title || download.SHA256 != fmt.Sprintf("%x", sha256.Sum256(data)) || download.SHA256 != b.SHA256 {
		t.Fatal("download differs from catalog")
	}
	info, err := epub.Inspect(f, b.File.Size)
	checkSave(t, err)
	if info.Version != version {
		t.Fatal(info)
	}
	m, err := metadata.Extract(f, b.File.Size, "EPUB")
	checkSave(t, err)

	files, err := os.ReadDir(root.Name() + "/receipt")
	checkSave(t, err)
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
			checkSave(t, err)
			old, _, err := db.OpenDownload(ctx, root, b.File.ID)
			checkSave(t, err)
			defer old.Close()
			d := b.Draft
			d.Title, d.TitleSort = "The Sea", "Sea, The"
			d.Authors = []Selection{{SortableName: metadata.SortableName{Name: "Jo Day", Sort: "Day, Jo"}}, {SortableName: metadata.SortableName{Name: "Ada Lee", Sort: "Lee, Ada"}}}
			d.Series = []SeriesSelection{{Selection: Selection{SortableName: metadata.SortableName{Name: "Journal", Sort: "Journal"}}, Position: "1.10"}}
			if version == "3.0" {
				d.Series = append(d.Series, SeriesSelection{Selection: Selection{ID: 1, SortableName: metadata.SortableName{Name: "Arc", Sort: "Arc"}}, Position: "1.1"})
			}
			p, err := db.PreviewEdit(ctx, id, d, version)
			checkSave(t, err)
			checkSave(t, saveReviewed(db, ctx, root, p))
			if err := saveReviewed(db, ctx, root, p); !errors.Is(err, ErrEditConflict) {
				t.Fatal(err)
			}
			previous, err := io.ReadAll(old)
			checkSave(t, err)
			original, err := io.ReadAll(src)
			checkSave(t, err)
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
			checkSave(t, err)
			checkSave(t, saveReviewed(db, ctx, root, p))
			d, m = savedBook(t, db, root, id, version)
			if m.Authors[0].Name != "Ada Lin" || m.Authors[1].Name != "Jo Day" || d.Revision != 2 {
				t.Fatal(m)
			}
			if version == "3.0" && (m.Series[0].PositionText != "1.1" || m.Series[1].PositionText != "1.10" || d.Series[1].Position != "1.1" || d.Series[0].Position != "1.10") {
				t.Fatal(d.Series, m.Series)
			}
			d.Series, d.Authors = nil, nil
			p, err = db.PreviewEdit(ctx, id, d, version)
			checkSave(t, err)
			checkSave(t, saveReviewed(db, ctx, root, p))
			d, m = savedBook(t, db, root, id, version)
			if len(m.Series)+len(m.Authors)+len(d.Series)+len(d.Authors) != 0 {
				t.Fatal(d, m)
			}
		})
	}
}

func TestSaveFailure(t *testing.T) {
	for _, step := range []string{"write", "after rename", "changed source"} {
		t.Run(step, func(t *testing.T) {
			ctx := t.Context()
			db, root, id, _ := editableArchive(t, targetPath, "3.0")
			p, err := db.PreviewEdit(ctx, id, EditDraft{Title: "New"}, "3.0")
			checkSave(t, err)
			data, err := root.ReadFile(targetPath)
			checkSave(t, err)
			switch step {
			case "write":
				// Escaping this title exceeds the package XML limit during ZIP writing.
				p, err = db.PreviewEdit(ctx, id, EditDraft{Title: strings.Repeat("&", 1<<20)}, "3.0")
			case "after rename":
				_, err = db.Exec(`CREATE TRIGGER fail BEFORE UPDATE ON books BEGIN SELECT RAISE(ABORT,'fail'); END`)
			case "changed source":
				data[10] ^= 1 // local ZIP timestamp, still a readable archive
				err = root.WriteFile(targetPath, data, 0600)
			}
			checkSave(t, err)
			err = saveReviewed(db, ctx, root, p)
			if err == nil {
				t.Fatal("expected failure")
			}
			if step == "changed source" && !errors.Is(err, ErrEditConflict) {
				t.Fatal(err)
			}
			afterRename := step == "after rename"
			if errors.Is(err, ErrAfterRename) != afterRename {
				t.Fatal(err)
			}
			got, err := root.ReadFile(targetPath)
			checkSave(t, err)
			files, err := os.ReadDir(filepath.Join(root.Name(), "receipt"))
			checkSave(t, err)
			book, err := db.Editable(ctx, id)
			checkSave(t, err)
			if len(files) != 1 || bytes.Equal(got, data) == afterRename || book.Draft.Revision != 0 || book.SHA256 != p.Before.SHA256 {
				t.Fatal(files, book)
			}
			if afterRename {
				// The transaction rolled back. Restore the matching original file.
				checkSave(t, root.WriteFile(targetPath, data, 0600))
				d, m := savedBook(t, db, root, id, "3.0")
				if d.Title != "Book" || m.Title != d.Title {
					t.Fatal(d, m)
				}
			}
		})
	}
}

func TestCleanupEPUBTemps(t *testing.T) {
	db, root, _, _ := editableArchive(t, targetPath, "3.0")
	const orphan = "receipt/.epub-edit-abandoned.tmp"
	checkSave(t, root.WriteFile(orphan, []byte("partial"), 0600))
	keep := []string{"receipt/.other.tmp", "receipt/.epub-edit-keep.txt", ".epub-edit-outside.tmp"}
	for _, name := range keep {
		checkSave(t, root.WriteFile(name, []byte("keep"), 0600))
	}
	db.CleanupEPUBTemps(t.Context(), root)
	if _, err := root.Lstat(orphan); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	for _, name := range keep {
		if data, err := root.ReadFile(name); err != nil || string(data) != "keep" {
			t.Fatal(name, err)
		}
	}
}

func TestCompetingSaves(t *testing.T) {
	ctx := t.Context()
	db, root, id, _ := editableArchive(t, targetPath, "3.0")
	p, err := db.PreviewEdit(ctx, id, EditDraft{Title: "Changed"}, "3.0")
	checkSave(t, err)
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
	checkSave(t, err)
	b, err := db.Editable(ctx, id)
	checkSave(t, err)
	b.Draft.Title = "New title"
	p, err := db.PreviewEdit(ctx, id, b.Draft, "2.0")
	checkSave(t, err)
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
		checkSave(t, err)
		err = saveReviewed(db, ctx, root, p)
		if field == "title" {
			checkSave(t, err)
		} else if !errors.Is(err, errIncompleteList) {
			t.Fatal(field, err)
		}
	}
	d, m := savedBook(t, db, root, id, "3.0")
	if d.Revision != 1 || len(m.Authors) != 2 || len(m.Series) != 2 || m.Series[1].PositionText != "5" {
		t.Fatal(d, m)
	}
}

func TestSplitSharedSeriesSort(t *testing.T) {
	for _, version := range []string{"2.0", "3.0"} {
		t.Run(version, func(t *testing.T) {
			ctx := t.Context()
			fields := `<meta name="calibre:series" content="Arc"/><meta name="calibre:series_index" content="1.10"/>`
			if version == "3.0" {
				fields = `<meta property="belongs-to-collection" id="s">Arc</meta>
					<meta property="collection-type" refines="#s">series</meta>
					<meta property="group-position" refines="#s">1.10</meta>`
			}
			db, root, id, src := editableArchive(t, targetPath, version, fields, `<meta name="calibre:title_sort" content="Book"/>`)
			other := metadata.Metadata{Title: "Other", Series: []metadata.Series{{SortableName: metadata.SortableName{Name: "Arc"}}}}
			checkSave(t, db.AddBook(ctx, other, File{Format: "PDF", Path: "other.pdf", Size: 42}, strings.Repeat("e", 64)))
			if version == "3.0" {
				// Older catalogs retained only the numeric value 1.1.
				_, err := db.Exec("UPDATE book_series SET position_text=NULL")
				checkSave(t, err)
			}
			old, err := root.Stat(targetPath)
			checkSave(t, err)
			d, _ := savedBook(t, db, root, id, version)
			original := d.Series[0].ID
			d.Series[0].ID = 0
			d.Series[0].Sort = "New sort"
			p, err := db.PreviewEdit(ctx, id, d, version)
			checkSave(t, err)
			source, err := epub.Open(src, src.Size())
			checkSave(t, err)
			plan := p
			err = plan.Reconcile(source)
			review := plan.After.Series
			checkSave(t, err)
			if review[0].Position != "1.10" || (len(plan.EPUBChanges) == 0) != (version == "2.0") {
				t.Fatal(review, p)
			}
			checkSave(t, saveReviewed(db, ctx, root, p))
			d, m := savedBook(t, db, root, id, version)
			if d.Series[0].ID == original || d.Series[0].Sort != "New sort" || d.Series[0].Position != "1.10" || m.Series[0].PositionText != "1.10" {
				t.Fatal(d, m)
			}
			now, err := root.Stat(targetPath)
			checkSave(t, err)
			if version == "2.0" && !os.SameFile(old, now) {
				t.Fatal("catalog-only edit replaced file")
			}
		})
	}
}

func TestSaveSeriesSort(t *testing.T) {
	for _, version := range []string{"2.0", "3.0"} {
		t.Run(version, func(t *testing.T) {
			ctx := t.Context()
			db, root, id, _ := editableArchive(t, targetPath, version)
			d := EditDraft{Title: "Book", TitleSort: "Book", Series: []SeriesSelection{{Selection: Selection{SortableName: metadata.SortableName{Name: "Journal"}}, Position: "1.10"}}}
			p, err := db.PreviewEdit(ctx, id, d, version)
			checkSave(t, err)
			checkSave(t, saveReviewed(db, ctx, root, p))
			old, err := root.Stat(targetPath)
			checkSave(t, err)
			_, err = db.Exec("UPDATE book_series SET position_text=NULL")
			checkSave(t, err)
			d, _ = savedBook(t, db, root, id, version)
			d.Series[0].Sort = "New sort"
			d.Series[0].Rename = true
			p, err = db.PreviewEdit(ctx, id, d, version)
			checkSave(t, err)
			checkSave(t, saveReviewed(db, ctx, root, p))
			d, m := savedBook(t, db, root, id, version)
			if d.Revision != 2 || d.Series[0].Sort != "New sort" || p.After.Series[0].Position != "1.1" {
				t.Fatal(d, p)
			}
			if version == "2.0" {
				now, err := root.Stat(targetPath)
				checkSave(t, err)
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
	checkSave(t, err)
	imp, err := db.BeginImport(ctx)
	checkSave(t, err)
	defer imp.Close()
	f, _, err := db.OpenDownload(ctx, root, p.Before.File.ID)
	checkSave(t, err)
	checkSave(t, f.Close())

	// A canceled request must leave no stage and must not run later.
	wait, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if err := saveReviewed(db, wait, root, p); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}

	imp.Close()
	checkSave(t, saveReviewed(db, ctx, root, p))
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
		checkSave(t, err)
		corrected := b.Draft.Authors[0]
		corrected.Name, corrected.Rename = "Ada Lovelace", true
		fresh := Selection{SortableName: metadata.SortableName{Name: "Ada"}}
		d := b.Draft
		d.Authors = []Selection{fresh}
		p, err := db.PreviewEdit(ctx, id, d, "3.0")
		checkSave(t, err)
		if err = saveReviewed(db, ctx, root, p); err == nil {
			t.Fatal("transferred a linked credit to another author")
		}
		d.Authors = []Selection{fresh, corrected}
		if !first {
			slices.Reverse(d.Authors)
		}
		p, err = db.PreviewEdit(ctx, id, d, "3.0")
		checkSave(t, err)
		checkSave(t, saveReviewed(db, ctx, root, p))
		got, m := savedBook(t, db, root, id, "3.0")
		for i, a := range d.Authors {
			if m.Authors[i].Name != a.Name || (got.Authors[i].ID == corrected.ID) != a.Rename {
				t.Fatal(first, got, m)
			}
		}
	}
}

const targetPath = "receipt/book.epub"

func checkSave(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func editableArchive(t *testing.T, targetPath, version string, fields ...string) (*DB, *os.Root, string, *bytes.Reader) {
	t.Helper()
	ctx := t.Context()
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	checkSave(t, err)
	t.Cleanup(func() { root.Close() })
	checkSave(t, root.Mkdir("receipt", 0700))
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, text := range map[string]string{
		"mimetype": "application/epub+zip",
		"META-INF/container.xml": `<container xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
			<rootfiles><rootfile full-path="book.opf"/></rootfiles></container>`,
		"book.opf": `<package xmlns="http://www.idpf.org/2007/opf" version="` + version + `" unique-identifier="pub">
			<metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
			<dc:identifier id="pub">urn:uuid:book</dc:identifier><dc:title>Book</dc:title><dc:language>en</dc:language>` + strings.Join(fields, "") + `
			</metadata><manifest><item id="ch" href="ch.xhtml" media-type="application/xhtml+xml"/></manifest>
			<spine><itemref idref="ch"/></spine></package>`,
		"ch.xhtml": "<html><body>Chapter</body></html>",
	} {
		entry, err := w.Create(name)
		checkSave(t, err)
		_, err = entry.Write([]byte(text))
		checkSave(t, err)
	}
	checkSave(t, w.Close())
	src := bytes.NewReader(buf.Bytes())
	checkSave(t, root.WriteFile(targetPath, buf.Bytes(), 0600))
	dbPath := filepath.Join(dir, "library.db")
	db, err := Open(dbPath, dir)
	checkSave(t, err)
	t.Cleanup(func() { db.Close() })
	_, err = db.Exec("INSERT INTO series(id,name,sort_name,name_key) VALUES(1,'Arc','Arc','arc')")
	checkSave(t, err)
	m, err := metadata.Extract(src, src.Size(), "EPUB")
	checkSave(t, err)
	checkSave(t, db.AddBook(ctx, m, File{Format: "EPUB", Path: targetPath, Size: src.Size()}, fmt.Sprintf("%x", sha256.Sum256(buf.Bytes()))))
	var book string
	checkSave(t, db.QueryRow("SELECT id FROM books").Scan(&book))
	return db, root, book, src
}

func groupPreview(t *testing.T, db *DB, id string) EditPreview {
	t.Helper()
	book, err := db.Editable(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	d := book.Draft
	d.Title, d.TitleSort = "The Sea", "Sea, The"
	slices.Reverse(d.Authors)
	d.Authors[0].Rename = true
	d.Authors[0].Name = "A. Day"
	d.Authors[0].Sort = "Day, A."
	// An explicit new identity with a matching name is intentional.
	d.Authors = append(d.Authors, Selection{SortableName: metadata.SortableName{Name: "Z.  Author", Sort: "Other"}})
	d.Series[0].Position = "0"
	d.Series = append(d.Series, SeriesSelection{Selection: Selection{SortableName: metadata.SortableName{Name: "Second"}}})
	p, err := db.PreviewEdit(t.Context(), id, d, "3.0")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSaveRevalidatesGroupsAndFile(t *testing.T) {
	for name, statement := range map[string]string{
		"newly shared author": `INSERT INTO book_authors SELECT f.book_id,a.id,1 FROM files f,authors a WHERE f.format='PDF' AND a.name='A & B'`,
		"renamed selection":   `UPDATE authors SET sort_name='Changed' WHERE name='Z. Author'`,
		"new matching series": `INSERT INTO series(name,sort_name,name_key) VALUES('SECOND','SECOND','second')`,
		"stale file":          `UPDATE files SET size_bytes=43`,
		"stale revision":      `UPDATE books SET metadata_revision=1`,
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			db, id := editCatalog(t)
			p := groupPreview(t, db, id)
			if _, err := db.Exec(statement); err != nil {
				t.Fatal(err)
			}
			tx, err := db.BeginTx(ctx, nil)
			checkSave(t, err)
			defer tx.Rollback()
			if err := p.revalidate(ctx, tx); !errors.Is(err, ErrEditConflict) {
				t.Fatal(err)
			}
		})
	}
}

func TestReconcileSameSpellingReplacement(t *testing.T) {
	const names = `<dc:creator id="a">Ada</dc:creator><meta property="file-as" refines="#a">Ada</meta>
 <meta property="belongs-to-collection" id="s">Arc</meta>
 <meta property="collection-type" refines="#s">series</meta>
 <meta property="file-as" refines="#s">Arc</meta><meta name="calibre:title_sort" content="Book"/>`
	for _, field := range []string{"authors", "series"} {
		t.Run(field, func(t *testing.T) {
			for _, linked := range []bool{false, true} {
				fields := names
				if linked {
					fields += `<meta property="alternate-script" refines="#a">Other author</meta>
    <meta property="alternate-script" refines="#s">Other series</meta>`
				}
				db, root, id, src := editableArchive(t, targetPath, "3.0", fields)
				d, _ := savedBook(t, db, root, id, "3.0")
				if field == "authors" {
					d.Authors[0].ID = 0
				} else {
					d.Series[0].ID = 0
				}
				p, err := db.PreviewEdit(t.Context(), id, d, "3.0")
				checkSave(t, err)
				source, err := epub.Open(src, src.Size())
				checkSave(t, err)
				err = p.Reconcile(source)
				if linked {
					if err == nil {
						t.Fatal("accepted replacement with linked metadata")
					}
					continue
				}
				checkSave(t, err)
				if len(p.EPUBChanges) != 1 || !strings.Contains(p.EPUBChanges[0].Field, "identity") {
					t.Fatal(p.EPUBChanges)
				}
				checkSave(t, db.SaveEPUB(t.Context(), root, p, source))
			}
		})
	}
}

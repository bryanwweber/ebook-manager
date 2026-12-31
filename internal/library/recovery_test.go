package library

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"uuid"

	"github.com/bryanwweber/ebook-manager/internal/epub"
	"github.com/bryanwweber/ebook-manager/internal/metadata"
)

const targetPath = "receipt/book.epub"

func checkRecovery(t *testing.T, err error) {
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
	checkRecovery(t, err)
	t.Cleanup(func() { root.Close() })
	checkRecovery(t, root.Mkdir("receipt", 0700))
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
		checkRecovery(t, err)
		_, err = entry.Write([]byte(text))
		checkRecovery(t, err)
	}
	checkRecovery(t, w.Close())
	src := bytes.NewReader(buf.Bytes())
	checkRecovery(t, root.WriteFile(targetPath, buf.Bytes(), 0600))
	dbPath := filepath.Join(dir, "library.db")
	db, err := Open(dbPath, dir)
	checkRecovery(t, err)
	t.Cleanup(func() { db.Close() })
	_, err = db.Exec("INSERT INTO series(id,name,sort_name,name_key) VALUES(1,'Arc','Arc','arc')")
	checkRecovery(t, err)
	m, err := metadata.Extract(src, src.Size(), "EPUB")
	checkRecovery(t, err)
	checkRecovery(t, db.AddBook(ctx, m, File{Format: "EPUB", Path: targetPath, Size: src.Size()}, fmt.Sprintf("%x", sha256.Sum256(buf.Bytes()))))
	var book string
	checkRecovery(t, db.QueryRow("SELECT id FROM books").Scan(&book))
	return db, root, book, src
}

// Produce a real verified replacement. Catalog IDs put Arc first, while
// the EPUB lists Journal first. The positions have the same numeric value.
func pendingBook(t *testing.T, targetPath string) (*DB, *os.Root, string, []byte) {
	t.Helper()
	ctx := t.Context()
	db, root, book, src := editableArchive(t, targetPath, "3.0")
	dir := root.Name()
	dbPath := filepath.Join(dir, "library.db")
	d := EditDraft{Title: "Book", TitleSort: "Book", Series: []SeriesSelection{
		{Selection: Selection{SortableName: metadata.SortableName{Name: "Journal"}}, Position: "1.10"},
		{Selection: Selection{ID: 1, SortableName: metadata.SortableName{Name: "Arc", Sort: "Arc"}}, Position: "1.1"},
	}}
	p, err := db.PreviewEdit(ctx, book, d, "3.0")
	checkRecovery(t, err)
	op := uuid.New()
	stage := "receipt/" + stageName(op)
	f, err := root.OpenFile(stage, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	checkRecovery(t, err)
	edit := epub.Edit{Series: []epub.Series{{Name: "Journal", Position: "1.10"}, {Name: "Arc", Position: "1.1"}}}
	_, err = epub.Rewrite(ctx, src, src.Size(), f, edit)
	checkRecovery(t, err)
	checkRecovery(t, f.Sync())
	checkRecovery(t, f.Close())
	data, err := root.ReadFile(stage)
	checkRecovery(t, err)
	checkRecovery(t, db.queueEPUBEdit(ctx, p, "3.0", op, sha256.Sum256(data), int64(len(data))))
	checkRecovery(t, db.Close())
	reopened, err := Open(dbPath, dir)
	checkRecovery(t, err)
	t.Cleanup(func() { reopened.Close() })
	return reopened, root, stage, data
}

func TestRecoverEPUBEdit(t *testing.T) {
	for _, state := range []string{"before rename", "after rename", "failed journal cleanup"} {
		t.Run(state, func(t *testing.T) {
			ctx := t.Context()
			db, root, stage, want := pendingBook(t, targetPath)
			switch state {
			case "after rename":
				checkRecovery(t, root.Rename(stage, targetPath))
			case "failed journal cleanup":
				_, err := db.Exec(`CREATE TRIGGER fail BEFORE DELETE ON pending_epub_edits BEGIN SELECT RAISE(ABORT,'fail'); END`)
				checkRecovery(t, err)
				if db.RecoverEPUBEdits(ctx, root) == nil {
					t.Fatal("expected failure")
				}
				if _, err := root.Lstat(stage); !errors.Is(err, fs.ErrNotExist) {
					t.Fatal("rename did not happen", err)
				}
				_, err = db.Exec("DROP TRIGGER fail")
				checkRecovery(t, err)
			}
			checkRecovery(t, db.RecoverEPUBEdits(ctx, root))
			checkRecovery(t, db.RecoverEPUBEdits(ctx, root))
			var id string
			checkRecovery(t, db.QueryRow("SELECT id FROM books").Scan(&id))
			b, err := db.Editable(ctx, id)
			checkRecovery(t, err)
			s := b.Draft.Series
			if b.Draft.Revision != 1 || len(s) != 2 || s[0].Name != "Arc" || s[0].Position != "1.1" || s[1].Name != "Journal" || s[1].Position != "1.10" {
				t.Fatal(b)
			}
			download, err := db.download(ctx, b.File.ID)
			checkRecovery(t, err)
			got, err := root.ReadFile(download.File.Path)
			checkRecovery(t, err)
			if !bytes.Equal(got, want) {
				t.Fatal("published bytes changed")
			}
			m, err := metadata.Extract(bytes.NewReader(got), download.File.Size, "EPUB")
			checkRecovery(t, err)
			if len(m.Series) != 2 || m.Series[0].Name != "Journal" || m.Series[0].PositionText != "1.10" || m.Series[1].Name != "Arc" || m.Series[1].PositionText != "1.1" {
				t.Fatal(m.Series)
			}
			if _, err := root.Lstat(stage); !errors.Is(err, fs.ErrNotExist) {
				t.Fatal("stage remains", err)
			}
		})
	}
}

func TestRecoverLiteralBackslash(t *testing.T) {
	const name = `receipt/A\B.epub`
	if filepath.Separator == '\\' {
		t.Skip("backslash is a path separator")
	}
	db, root, _, want := pendingBook(t, name)
	checkRecovery(t, db.RecoverEPUBEdits(t.Context(), root))
	got, err := root.ReadFile(name)
	checkRecovery(t, err)
	if !bytes.Equal(got, want) {
		t.Fatal("literal backslash filename was not replaced")
	}
}

func TestRecoverRefusesUnexpectedState(t *testing.T) {
	for _, state := range []string{"changed original", "changed stage", "missing stage", "missing original", "extra stage", "symlink stage", "symlink parent", "stale catalog", "invalid operation"} {
		t.Run(state, func(t *testing.T) {
			db, root, stage, data := pendingBook(t, targetPath)
			switch state {
			case "changed original", "changed stage":
				name := targetPath
				if state == "changed stage" {
					name = stage
				}
				b, err := root.ReadFile(name)
				checkRecovery(t, err)
				b[0] ^= 1
				checkRecovery(t, root.WriteFile(name, b, 0600))
			case "missing stage":
				checkRecovery(t, root.Remove(stage))
			case "missing original":
				checkRecovery(t, root.Remove(targetPath))
			case "extra stage":
				checkRecovery(t, root.WriteFile(targetPath, data, 0600))
			case "symlink stage":
				checkRecovery(t, root.Rename(stage, "receipt/other"))
				checkRecovery(t, root.Symlink("other", stage))
			case "symlink parent":
				checkRecovery(t, root.Rename("receipt", "other"))
				checkRecovery(t, root.Symlink("other", "receipt"))
			case "stale catalog":
				_, err := db.Exec("UPDATE books SET metadata_revision=2")
				checkRecovery(t, err)
			case "invalid operation":
				_, err := db.Exec("UPDATE pending_epub_edits SET operation_id='../other'")
				checkRecovery(t, err)
			}
			original, err := root.ReadFile(targetPath)
			if !errors.Is(err, fs.ErrNotExist) {
				checkRecovery(t, err)
			}
			if err := db.RecoverEPUBEdits(t.Context(), root); err == nil {
				t.Fatal("unexpected recovery")
			}
			got, err := root.ReadFile(targetPath)
			if !errors.Is(err, fs.ErrNotExist) {
				checkRecovery(t, err)
			}
			if !bytes.Equal(got, original) {
				t.Fatal("overwrote target")
			}
			var pending int
			checkRecovery(t, db.QueryRow("SELECT count(*) FROM pending_epub_edits").Scan(&pending))
			if pending != 1 {
				t.Fatal("lost journal")
			}
			if _, err := root.Lstat(stage); state != "missing stage" {
				checkRecovery(t, err)
			}
		})
	}
}

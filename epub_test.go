package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bryanwweber/ebook-manager/internal/library"
	"github.com/bryanwweber/ebook-manager/internal/metadata"
)

const fontManifest = `<encryption xmlns:enc="http://www.w3.org/2001/04/xmlenc#">
<enc:EncryptedData><enc:EncryptionMethod Algorithm="http://www.idpf.org/2008/embedding"/>
<enc:CipherData><enc:CipherReference URI="text/font.otf"/></enc:CipherData></enc:EncryptedData></encryption>`

func sampleEPUB(t *testing.T, extra map[string]string) string {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	files := map[string]string{
		"mimetype":               "application/epub+zip",
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="text/book.opf"/></rootfiles></container>`,
		"text/book.opf": `<package><metadata><title>Sample</title></metadata>
		<manifest><item id="chapter" href="chapter.xhtml" media-type="application/xhtml+xml"/>
		<item id="font" href="font.otf" media-type="font/otf"/></manifest>
		<spine><itemref idref="chapter"/></spine></package>`,
		"text/chapter.xhtml": "<html><body>Test chapter</body></html>",
		"text/font.otf":      "font data",
	}
	for name, data := range extra {
		files[name] = data
	}
	for name, data := range files {
		f, err := w.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func TestDirectEPUB(t *testing.T) {
	i, calls := newInbox(t)
	i.cfg.activation = filepath.Join(t.TempDir(), "absent")
	source := filepath.Join(i.cfg.inbox, "one.EpUb")
	write(t, source, "partial")
	scan(t, i, 1)
	data := sampleEPUB(t, map[string]string{"META-INF/encryption.xml": fontManifest})
	write(t, source, data)
	scan(t, i, 1)
	h := handler(t, i.cfg.library)
	if len(entries(t, h)) != 0 {
		t.Fatal("premature import")
	}
	scan(t, i, 1)
	items := entries(t, h)
	if len(items) != 1 || items[0].Title != "Sample" || get(h, items[0].Links[0].Href).Body.String() != data {
		t.Fatal("unexpected OPDS entry or download", items)
	}
	if original, err := os.ReadFile(source); err != nil || string(original) != data {
		t.Fatal("source changed", err)
	}
	write(t, filepath.Join(i.cfg.inbox, "two.epub"), data)
	i.seen = nil
	scan(t, i, 2)
	if len(*calls) != 0 || len(entries(t, h)) != 1 {
		t.Fatal("unexpected fulfillment or duplicate")
	}
}

func TestDirectEPUBRejectsInvalidInput(t *testing.T) {
	i, _ := newInbox(t)
	oversized := filepath.Join(i.cfg.inbox, "large.epub")
	write(t, oversized, "")
	if err := os.Truncate(oversized, metadata.MaxEPUBSize+1); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{
		"broken":    "not a zip",
		"crc":       strings.Replace(sampleEPUB(t, nil), "Test chapter", "Lost chapter", 1),
		"mime":      sampleEPUB(t, map[string]string{"mimetype": "application/zip"}),
		"empty":     sampleEPUB(t, map[string]string{"text/chapter.xhtml": ""}),
		"rights":    sampleEPUB(t, map[string]string{"META-INF/rights.xml": "private"}),
		"lcp":       sampleEPUB(t, map[string]string{"META-INF/license.lcpl": "private"}),
		"encrypted": sampleEPUB(t, map[string]string{"META-INF/encryption.xml": strings.Replace(fontManifest, "embedding", "unknown", 1)}),
		"nonfont":   sampleEPUB(t, map[string]string{"META-INF/encryption.xml": strings.Replace(fontManifest, "font.otf", "chapter.xhtml", 1)}),
	} {
		write(t, filepath.Join(i.cfg.inbox, name+".epub"), data)
	}
	scan(t, i, 2)
	if files, err := os.ReadDir(i.cfg.library); err != nil || len(files) != 1 || files[0].Name() != "library.db" {
		t.Fatal("invalid input left files", files, err)
	}
}

func TestDirectEPUBAlreadyFulfilled(t *testing.T) {
	i, _ := newInbox(t)
	data := sampleEPUB(t, nil)
	i.fulfill = func(_ context.Context, _ *library.DB, _ string, _ []byte, work string) error {
		return os.WriteFile(filepath.Join(work, "fulfilled.epub"), []byte(data), 0600)
	}
	if err := i.importBook(t.Context(), "ticket.acsm", []byte("ticket")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(i.cfg.inbox, "copy.epub"), data)
	scan(t, i, 2)
	if _, err := os.Stat(filepath.Join(i.cfg.library, fmt.Sprintf("%x", sha256.Sum256([]byte(data))))); !os.IsNotExist(err) || len(entries(t, handler(t, i.cfg.library))) != 1 {
		t.Fatal("duplicate import", err)
	}
}

func TestDirectEPUBRetry(t *testing.T) {
	i, _ := newInbox(t)
	data := sampleEPUB(t, nil)
	write(t, filepath.Join(i.cfg.inbox, "retry.epub"), data)
	if _, err := i.db.Exec("CREATE TRIGGER fail BEFORE INSERT ON books BEGIN SELECT RAISE(ABORT,'failed'); END"); err != nil {
		t.Fatal(err)
	}
	scan(t, i, 2)
	path := filepath.Join(i.cfg.library, fmt.Sprintf("%x", sha256.Sum256([]byte(data))), "retry.epub")
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := i.db.Exec("DROP TRIGGER fail"); err != nil {
		t.Fatal(err)
	}
	i.seen = nil
	scan(t, i, 2)
	after, err := os.Stat(path)
	if err != nil || !os.SameFile(before, after) || len(entries(t, handler(t, i.cfg.library))) != 1 {
		t.Fatal("receipt recovery failed", err)
	}
}

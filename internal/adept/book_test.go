package adept

import (
	"archive/zip"
	"bytes"
	"os"
	"testing"
)

func TestDownloadLimit(t *testing.T) {
	var book bytes.Buffer
	z := zip.NewWriter(&book)
	if _, err := z.Create("mimetype"); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	limit := int64(book.Len())
	work := t.TempDir()
	body := bytes.NewBuffer(append(book.Bytes(), 'x', 'y'))
	if _, err := saveDownload(body, limit, work, "Book", nil, ""); err != ErrDownloadTooLarge || body.Len() != 1 {
		t.Fatalf("overflow: %v, %d bytes unread", err, body.Len())
	}
	if files, err := os.ReadDir(work); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
	if _, err := saveDownload(&book, limit, work, "Book", nil, ""); err != nil {
		t.Fatal(err)
	}
}

package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bryanwweber/ebook-manager/internal/adept"
	"github.com/bryanwweber/ebook-manager/internal/epub"
	"github.com/bryanwweber/ebook-manager/internal/library"
)

func newInbox(t *testing.T) (*inbox, *[]string) {
	t.Helper()
	cfg := config{inbox: t.TempDir(), library: t.TempDir(), activation: t.TempDir(), interval: time.Millisecond}
	for _, name := range []string{"activation.xml", "device.xml", "devicesalt"} {
		write(t, filepath.Join(cfg.activation, name), "")
	}
	var calls []string
	i := &inbox{cfg: cfg, db: openDB(t, cfg.library), fulfill: func(ctx context.Context, db *library.DB, activation string, data []byte, work string) error {
		calls = append(calls, string(data))
		if string(data) == "reject" {
			return errors.New("private license")
		}
		if err := os.WriteFile(filepath.Join(work, "A book.epub"), data, 0600); err != nil {
			return err
		}
		if string(data) == "failed download" {
			return errors.New("private license")
		}
		return nil
	}}
	return i, &calls
}

func scan(t *testing.T, i *inbox, n int) {
	t.Helper()
	for range n {
		if err := i.scan(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestStableAndDuplicateTickets(t *testing.T) {
	i, calls := newInbox(t)
	ticket := filepath.Join(i.cfg.inbox, "Book.ACSM")
	write(t, ticket, "partial")
	for _, name := range []string{".sync.acsm", "other.txt", "nested/book.acsm"} {
		write(t, filepath.Join(i.cfg.inbox, name), "ignored")
	}
	if err := os.Symlink(ticket, filepath.Join(i.cfg.inbox, "link.acsm")); err != nil {
		t.Fatal(err)
	}
	scan(t, i, 1)
	write(t, ticket, "first")
	scan(t, i, 1)
	if len(*calls) != 0 {
		t.Fatal(*calls)
	}
	scan(t, i, 2)
	if err := os.Rename(ticket, filepath.Join(i.cfg.inbox, "copy.ascm")); err != nil {
		t.Fatal(err)
	}
	write(t, ticket, "second")
	scan(t, i, 2)
	scan(t, &inbox{cfg: i.cfg, db: openDB(t, i.cfg.library), fulfill: i.fulfill}, 2)
	if !slices.Equal(*calls, []string{"first", "second"}) {
		t.Fatal(*calls)
	}
	if len(entries(t, handler(t, i.cfg.library))) != 2 {
		t.Fatal("missing imports")
	}
}

func TestFailedTickets(t *testing.T) {
	i, calls := newInbox(t)
	var logs bytes.Buffer
	old := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(old)
	for name, data := range map[string]string{"a": "reject", "b": "failed download", "c": "success"} {
		write(t, filepath.Join(i.cfg.inbox, name+".acsm"), data)
	}
	scan(t, i, 3)
	if !slices.Equal(*calls, []string{"reject", "failed download", "success"}) ||
		strings.Count(logs.String(), "INFO Received ACSM request") != 3 ||
		strings.Count(logs.String(), "INFO Imported book") != 1 ||
		strings.Count(logs.String(), "ERROR Could not import ACSM request") != 2 ||
		strings.Contains(logs.String(), "private license") {
		t.Fatal(*calls, logs.String())
	}
	files, err := os.ReadDir(i.cfg.library)
	if err != nil || len(files) != 2 {
		t.Fatal(files, err)
	}
	if err = os.Remove(filepath.Join(i.cfg.activation, "devicesalt")); err != nil {
		t.Fatal(err)
	}
	if err = i.importBook(t.Context(), "new.acsm", []byte("new")); err == nil || len(*calls) != 3 {
		t.Fatal("missing activation")
	}
	write(t, filepath.Join(i.cfg.activation, "devicesalt.b64"), "YWJj")
	if err = i.importBook(t.Context(), "new.acsm", []byte("new")); err != nil {
		t.Fatal(err)
	}
}

func TestInvalidOutput(t *testing.T) {
	i, _ := newInbox(t)
	for _, name := range []string{"empty.pdf", "other.txt", "link.pdf", "multiple.epub"} {
		i.fulfill = func(_ context.Context, _ *library.DB, _ string, _ []byte, dir string) error {
			path := filepath.Join(dir, name)
			switch name {
			case "empty.pdf":
				write(t, path, "")
			case "link.pdf":
				return os.Symlink("target", path)
			case "multiple.epub":
				write(t, path, "one")
				write(t, path+".pdf", "two")
			default:
				write(t, path, "wrong")
			}
			return nil
		}
		if err := i.importBook(t.Context(), "test.acsm", []byte(name)); err == nil {
			t.Error(name)
		}
	}
}

func TestWatchAndDownload(t *testing.T) {
	i, _ := newInbox(t)
	h := handler(t, i.cfg.library)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); i.watch(ctx) }()
	defer func() { cancel(); <-done }()
	write(t, filepath.Join(i.cfg.inbox, "new.ASCM"), "new book")
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		items := entries(t, h)
		if len(items) == 1 && get(h, items[0].Links[0].Href).Body.String() == "new book" {
			return
		}
	}
	t.Fatal("watcher did not publish the book")
}

func TestShutdownCancelsImport(t *testing.T) {
	i, _ := newInbox(t)
	write(t, filepath.Join(i.cfg.inbox, "pending.acsm"), "pending")
	scan(t, i, 1)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started := make(chan struct{})
	i.fulfill = func(ctx context.Context, _ *library.DB, _ string, _ []byte, _ string) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}
	done := make(chan struct{})
	go func() { defer close(done); i.watch(ctx) }()
	select {
	case <-started:
		cancel()
	case <-time.After(3 * time.Second):
		t.Fatal("fulfillment did not start")
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("watcher did not stop")
	}
	if files, err := os.ReadDir(i.cfg.library); err != nil || len(files) != 1 || files[0].Name() != "library.db" {
		t.Fatal(files, err)
	}
}

func TestFulfillmentFailureDoesNotPublish(t *testing.T) {
	for _, failure := range []error{adept.ErrProcessing, adept.ErrDownloadTooLarge} {
		t.Run(failure.Error(), func(t *testing.T) {
			i, _ := newInbox(t)
			i.fulfill = func(_ context.Context, _ *library.DB, _ string, _ []byte, work string) error {
				write(t, filepath.Join(work, "licensed.epub"), "encrypted")
				write(t, filepath.Join(work, ".processed-partial"), "partial")
				return fmt.Errorf("%w: private license", failure)
			}
			if err := i.importBook(t.Context(), "test.acsm", []byte("ticket")); err != failure {
				t.Fatalf("expected only the safe fulfillment error, got %v", err)
			}
			if files, err := os.ReadDir(i.cfg.library); err != nil || len(files) != 1 || files[0].Name() != "library.db" {
				t.Fatal("failed fulfillment left a receipt or a staged file", files, err)
			}
		})
	}
}

func TestSaveDuringFulfillment(t *testing.T) {
	db, root, _, id := editorFixture(t, "3.0")
	i, _ := newInbox(t)
	i.db, i.cfg.library = db, root.Name()
	original, err := root.ReadFile("one.epub")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	preview, err := db.PreviewEdit(ctx, id, library.EditDraft{Title: "Revised"}, "3.0")
	if err != nil {
		t.Fatal(err)
	}

	started, release := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.(http.Flusher).Flush()
		close(started)
		select {
		case <-release:
			w.Write(original)
		case <-r.Context().Done():
		case <-ctx.Done():
		}
	}))
	defer server.Close()
	i.fulfill = func(ctx context.Context, _ *library.DB, _ string, _ []byte, work string) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
		if err != nil {
			return err
		}
		resp, err := server.Client().Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(work, "copy.epub"), data, 0600)
	}
	done := make(chan error, 1)
	go func() { done <- i.importBook(ctx, "copy.acsm", []byte("ticket")) }()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("import ended before download: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	source, err := epub.Open(bytes.NewReader(original), int64(len(original)))
	if err != nil {
		t.Fatal(err)
	}
	if err = preview.Reconcile(source); err == nil {
		err = db.SaveEPUB(ctx, root, preview, source)
	}
	close(release)
	if importErr := <-done; importErr != nil || err != nil {
		t.Fatalf("save: %v, import: %v", err, importErr)
	}
	// A copy of the original download still matches the edited book.
	var count int
	if err := db.QueryRow("SELECT count(*) FROM files").Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	book, err := db.Editable(ctx, id)
	if err != nil || book.Draft.Title != "Revised" {
		t.Fatal(book, err)
	}
}

func TestShutdownAfterFulfillmentKeepsReceipt(t *testing.T) {
	i, calls := newInbox(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	fulfill := i.fulfill
	i.fulfill = func(ctx context.Context, db *library.DB, activation string, data []byte, work string) error {
		err := fulfill(ctx, db, activation, data, work)
		cancel() // Shutdown between successful fulfillment and writer acquisition.
		return err
	}
	data := []byte("completed")
	if err := i.importBook(ctx, "book.acsm", data); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	i.fulfill = fulfill
	if err := i.importBook(t.Context(), "book.acsm", data); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 1 || len(entries(t, handler(t, i.cfg.library))) != 1 {
		t.Fatal("lost completed receipt", *calls)
	}
}

func TestRegistrationRetry(t *testing.T) {
	i, calls := newInbox(t)
	i.db.Close()
	data := []byte("retry")
	if err := i.importBook(t.Context(), "retry.acsm", data); err == nil {
		t.Fatal("registered with closed database")
	}
	i.db = openDB(t, i.cfg.library)
	if err := i.importBook(t.Context(), "retry.acsm", data); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 1 || len(entries(t, handler(t, i.cfg.library))) != 1 {
		t.Fatal("receipt retry failed", *calls)
	}
}

func TestRegisterEmbeddedMetadata(t *testing.T) {
	i, calls := newInbox(t)
	if _, err := i.db.Exec(`INSERT INTO authors VALUES(7,'Ada Smith','Smith, Ada','ada smith');
        INSERT INTO series VALUES(10,'An Arc','Arc, An','an arc')`); err != nil {
		t.Fatal(err)
	}
	var cover, book bytes.Buffer
	if err := png.Encode(&cover, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	w := zip.NewWriter(&book)
	for path, content := range map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="pkg.opf"/></rootfiles></container>`,
		"pkg.opf": `<package><metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
            <dc:title>The Book</dc:title><meta name="calibre:title_sort" content="Book, The"/>
            <dc:creator>Ada Smith</dc:creator><dc:creator>Someone Else</dc:creator><dc:creator>Ada Smith</dc:creator>
            <dc:language>en</dc:language><dc:language>en-GB</dc:language>
            <dc:publisher>Press</dc:publisher><dc:date>2023-01-02</dc:date><dc:description>Summary</dc:description>
            <dc:identifier>urn:isbn:0123456789</dc:identifier><dc:identifier>urn:isbn:0123456789</dc:identifier>
            <meta name="calibre:series" content="An Arc"/><meta name="calibre:series_index" content="2.5"/>
            <meta name="calibre:rating" content="7"/><meta name="cover" content="front"/>
        </metadata><manifest><item id="front" href="image.png"/></manifest></package>`,
		"image.png": cover.String(),
	} {
		f, err := w.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := i.importBook(t.Context(), "sample.acsm", book.Bytes()); err != nil {
			t.Fatal(err)
		}
	}
	h := handler(t, i.cfg.library)
	items := entries(t, h)
	if len(*calls) != 1 || len(items) != 1 || items[0].Title != "The Book" || items[0].Authors == nil || items[0].Authors.Name != "Ada Smith & Someone Else" {
		t.Fatal("unexpected catalog", items)
	}
	if !bytes.Equal(get(h, items[0].Links[0].Href).Body.Bytes(), book.Bytes()) {
		t.Fatal("changed book")
	}
	var path, digest string
	err := i.db.QueryRow(`SELECT b.cover_path,f.sha256 FROM books b
      JOIN files f ON f.book_id=b.id JOIN book_series bs ON bs.book_id=b.id
      JOIN book_languages l ON l.book_id=b.id JOIN identifiers i ON i.book_id=b.id
      JOIN book_authors a ON a.book_id=b.id JOIN authors au ON a.author_id=au.id
      WHERE b.title_sort='Book, The' AND b.publisher='Press' AND b.description='Summary'
        AND b.publication_date='2023-01-02' AND b.rating=7 AND b.page_count IS NULL
        AND a.position=0 AND au.id=7 AND au.sort_name='Smith, Ada'
        AND bs.series_id=10 AND bs.position=2.5 AND l.language='eng'
        AND i.type='isbn' AND i.value='0123456789'`).Scan(&path, &digest)
	if err != nil || digest != fmt.Sprintf("%x", sha256.Sum256(book.Bytes())) {
		t.Fatal(err, digest)
	}
	data, err := os.ReadFile(filepath.Join(i.cfg.library, path))
	if err != nil || !bytes.Equal(data, cover.Bytes()) {
		t.Fatal("missing cover", err)
	}
}

func TestMetadataFallback(t *testing.T) {
	i, _ := newInbox(t)
	if err := i.importBook(t.Context(), "sample.acsm", []byte("malformed epub")); err != nil {
		t.Fatal(err)
	}
	items := entries(t, handler(t, i.cfg.library))
	if len(items) != 1 || items[0].Title != "A book" || items[0].Authors != nil {
		t.Fatal(items)
	}
}

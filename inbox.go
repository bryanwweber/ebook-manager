package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bryanwweber/ebook-manager/internal/adept"
	"github.com/bryanwweber/ebook-manager/internal/library"
	"github.com/bryanwweber/ebook-manager/internal/metadata"
)

type observation struct {
	info      os.FileInfo
	processed bool
}

func (o observation) matches(info os.FileInfo) bool {
	return o.info != nil && os.SameFile(o.info, info) && o.info.Size() == info.Size() && o.info.ModTime().Equal(info.ModTime())
}

type inbox struct {
	db      *library.DB
	cfg     config
	seen    map[string]observation
	fulfill func(ctx context.Context, db *library.DB, activation string, ticket []byte, work string) error
}

func (i *inbox) watch(ctx context.Context) {
	for ctx.Err() == nil {
		if err := i.scan(ctx); err != nil {
			slog.Error("Cannot scan the inbox", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(i.cfg.interval):
		}
	}
}

func (i *inbox) scan(ctx context.Context) error {
	dir, err := os.OpenRoot(i.cfg.inbox)
	if err != nil {
		return err
	}
	defer dir.Close()
	files, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return err
	}
	next := make(map[string]observation)
	for _, file := range files {
		if ctx.Err() != nil {
			return nil
		}
		name := file.Name()
		ext := strings.ToLower(filepath.Ext(name))
		if strings.HasPrefix(name, ".") || (ext != ".acsm" && ext != ".ascm" && ext != ".epub") || !file.Type().IsRegular() {
			continue
		}
		info, err := file.Info()
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				slog.Warn("Cannot inspect inbox file", "file", name, "error", err)
			}
			continue
		}
		if !info.Mode().IsRegular() {
			continue
		}
		previous := i.seen[name]
		if !previous.matches(info) {
			next[name] = observation{info: info}
			continue
		}
		next[name] = previous
		if previous.processed {
			continue
		}
		if ext == ".epub" {
			processed, err := i.importEPUB(ctx, dir, name, previous)
			if processed {
				next[name] = observation{info: info, processed: true}
			}
			if err != nil {
				slog.Error("Could not import EPUB", "file", name, "error", err)
			}
			continue
		}
		data, err := dir.ReadFile(name)
		if err != nil {
			slog.Warn("Cannot read ACSM request", "ticket", name, "error", err)
			continue
		}
		// Recheck after reading in case a sync replaced the ticket mid-copy.
		info, err = dir.Lstat(name)
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				slog.Warn("Cannot recheck ACSM request", "ticket", name, "error", err)
			}
			continue
		}
		if !previous.matches(info) {
			continue
		}
		next[name] = observation{info: info, processed: true}
		slog.Info("Received ACSM request", "ticket", name)
		if err := i.importBook(ctx, name, data); err != nil {
			slog.Error("Could not import ACSM request", "ticket", name, "error", err)
		}
	}
	i.seen = next
	return nil
}

func (i *inbox) importBook(ctx context.Context, ticket string, data []byte) error {
	dest := filepath.Join(i.cfg.library, fmt.Sprintf("%x", sha256.Sum256(data)))
	// The single watcher can skip fulfillment based on the receipt directory
	// alone. Only inspect its contents while holding the writer.
	if _, err := os.Lstat(dest); err == nil { // #nosec G703 -- Only a hex SHA-256 digest is appended to the configured library.
		return i.publishTicket(ctx, ticket, dest, "")
	} else if !os.IsNotExist(err) {
		return err
	}
	for _, path := range []string{
		filepath.Join(i.cfg.activation, "activation.xml"),
		filepath.Join(i.cfg.activation, "device.xml"),
		adept.DeviceSaltPath(i.cfg.activation),
	} {
		if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
			return errors.New("activation is incomplete, check EBOOK_ACTIVATION")
		}
	}
	work, err := os.MkdirTemp(i.cfg.library, ".fulfill-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	download, cancel := context.WithTimeout(ctx, 180*time.Second)
	defer cancel()
	if err = i.fulfill(download, i.db, i.cfg.activation, data, work); err != nil {
		// Never log signed URLs, server responses or license data.
		if download.Err() != nil {
			return download.Err()
		}
		if errors.Is(err, adept.ErrDownloadTooLarge) {
			return adept.ErrDownloadTooLarge
		}
		if errors.Is(err, adept.ErrProcessing) {
			return adept.ErrProcessing
		}
		return errors.New("fulfillment failed")
	}
	return i.publishTicket(ctx, ticket, dest, work)
}

func (i *inbox) publishTicket(ctx context.Context, ticket, dest, work string) error {
	wait := ctx
	if work != "" {
		// After fulfillment, finish publishing the receipt even on shutdown.
		// Registration can retry from it without redeeming the ticket again.
		wait = context.WithoutCancel(ctx)
	}
	imp, err := i.db.BeginImport(wait)
	if err != nil {
		return err
	}
	defer imp.Close()
	if info, err := os.Lstat(dest); err == nil { // #nosec G703 -- Receipt names are hex digests. Lstat rejects symlinks below.
		if !info.IsDir() {
			return errors.New("import destination is occupied")
		}
		if err := i.register(ctx, imp, dest); err != nil {
			return err
		}
		slog.Info("Book already imported", "ticket", ticket)
		return nil
	} else if !os.IsNotExist(err) || work == "" {
		return err
	}
	files, err := os.ReadDir(work)
	if err != nil {
		return err
	}
	if len(files) != 1 {
		return errors.New("expected one fulfilled book")
	}
	info, err := files[0].Info()
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || mediaTypes[strings.ToLower(filepath.Ext(info.Name()))] == "" {
		return errors.New("expected a nonempty EPUB or PDF")
	}
	// Rename on the same filesystem publishes the book and its receipt together.
	if err = os.Rename(work, dest); err != nil { // #nosec G703 -- Publish private staging under the hex ticket digest.
		return err
	}
	if err := i.register(ctx, imp, dest); err != nil {
		return err
	}
	slog.Info("Imported book", "ticket", ticket, "book", info.Name())
	return nil
}

// A committed receipt prevents another fulfillment even if SQLite was unavailable.
func (i *inbox) register(ctx context.Context, imp *library.Import, dest string) error {
	files, err := os.ReadDir(dest)
	if err != nil {
		return err
	}
	if len(files) != 1 || !files[0].Type().IsRegular() {
		return errors.New("invalid book receipt")
	}
	name := files[0].Name()
	ext := filepath.Ext(name)
	if mediaTypes[strings.ToLower(ext)] == "" {
		return errors.New("unsupported receipt format")
	}
	relative := filepath.ToSlash(filepath.Join(filepath.Base(dest), name))
	if exists, err := i.db.HasFile(ctx, relative); err != nil || exists {
		return err
	}
	f, err := os.Open(filepath.Join(dest, name)) // #nosec G304 G703 -- A regular ReadDir entry inside the checked digest directory.
	if err != nil {
		return err
	}
	defer f.Close()
	hash := sha256.New()
	size, err := io.Copy(hash, f)
	if err != nil {
		return err
	}
	digest := fmt.Sprintf("%x", hash.Sum(nil))
	if exists, err := i.db.HasDigest(ctx, digest); err != nil || exists {
		return err
	}
	return i.registerFile(ctx, imp, f, relative, size, digest)
}

func (i *inbox) registerFile(ctx context.Context, imp *library.Import, f *os.File, relative string, size int64, digest string) error {
	name := filepath.Base(relative)
	ext := filepath.Ext(name)
	file := library.File{Path: relative, Format: strings.ToUpper(ext[1:]), Size: size}
	m, err := metadata.Extract(f, size, file.Format)
	if err != nil {
		// Parser errors can include private document contents.
		slog.Warn("Could not read all embedded metadata", "format", file.Format)
	}
	if m.Title == "" {
		m.Title = strings.TrimSuffix(name, ext)
	}
	return imp.AddBook(ctx, m, file, digest)
}

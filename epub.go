package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/bryanwweber/ebook-manager/internal/epub"
)

// Return false when the source needs another observation before processing.
func (i *inbox) importEPUB(ctx context.Context, dir *os.Root, name string, previous observation) (bool, error) {
	if previous.info.Size() > epub.MaxSize {
		return true, errors.New("EPUB exceeds size limit")
	}
	src, err := dir.Open(name)
	if err != nil {
		return false, err
	}
	defer src.Close()
	info, err := src.Stat()
	if err != nil || !previous.matches(info) {
		return false, err
	}
	work, err := os.MkdirTemp(i.cfg.library, ".epub-")
	if err != nil {
		return true, err
	}
	defer os.RemoveAll(work)
	path := filepath.Join(work, name)
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600) // #nosec G304 -- ReadDir supplies a single name inside a fresh private staging directory.
	if err != nil {
		return true, err
	}
	hash := sha256.New()
	size, copyErr := io.Copy(io.MultiWriter(out, hash), io.LimitReader(src, info.Size()+1))
	if err := errors.Join(copyErr, out.Close()); err != nil {
		return true, err
	}
	info, err = dir.Lstat(name)
	if err != nil || !previous.matches(info) || size != info.Size() {
		return false, err
	}
	digest := fmt.Sprintf("%x", hash.Sum(nil))
	// Skip ZIP validation for known inbox copies on restart. Recheck before publication.
	if exists, err := i.db.HasDigest(ctx, digest); err != nil || exists {
		return true, err
	}
	staged, err := os.Open(path) // #nosec G304 -- Reopen the file just created exclusively in private staging.
	if err != nil {
		return true, err
	}
	defer staged.Close()
	if err := epub.Validate(ctx, staged, size); err != nil {
		return true, err
	}
	imp, err := i.db.BeginImport(ctx)
	if err != nil {
		return false, err
	}
	defer imp.Close()
	if exists, err := i.db.HasDigest(ctx, digest); err != nil || exists {
		return true, err
	}
	dest := filepath.Join(i.cfg.library, digest)
	if existing, err := os.Lstat(dest); err == nil {
		if !existing.IsDir() {
			return true, errors.New("import destination is occupied")
		}
		return true, i.register(ctx, imp, dest)
	} else if !os.IsNotExist(err) {
		return true, err
	}
	if err := os.Rename(work, dest); err != nil {
		return true, err
	}
	relative := filepath.ToSlash(filepath.Join(digest, name))
	if err := i.registerFile(ctx, imp, staged, relative, size, digest); err != nil {
		return true, err
	}
	slog.Info("Imported EPUB", "file", name)
	return true, nil
}

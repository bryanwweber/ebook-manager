package adept

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/bryanwweber/ebook-manager/internal/epub"
)

func filename(title string) string {
	name := strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, title)
	name = strings.Trim(name, " .")
	if len(name) > 200 {
		name = name[:200]
		for !utf8.ValidString(name) {
			name = name[:len(name)-1]
		}
		name = strings.TrimRight(name, " .")
	}
	if name == "" {
		return "Book"
	}
	stem, _, _ := strings.Cut(strings.ToUpper(name), ".")
	stem = strings.TrimSpace(stem)
	if stem == "CON" || stem == "PRN" || stem == "AUX" || stem == "NUL" ||
		(len(stem) == 4 && (stem[:3] == "COM" || stem[:3] == "LPT") && stem[3] >= '1' && stem[3] <= '9') {
		return "_" + name
	}
	return name
}

var ErrDownloadTooLarge = fmt.Errorf("book download exceeds %d MiB", epub.MaxSize>>20)

func download(ctx context.Context, work, src, title string, rights []byte, resource string) (string, error) {
	body, err := send(ctx, src, nil)
	if err != nil {
		return "", err
	}
	defer body.Close()
	return saveDownload(body, epub.MaxSize, work, title, rights, resource)
}

func saveDownload(body io.Reader, limit int64, work, title string, rights []byte, resource string) (string, error) {
	tmp, err := os.CreateTemp(work, ".download-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	size, err := io.Copy(tmp, io.LimitReader(body, limit+1))
	if size > limit {
		return "", ErrDownloadTooLarge
	}
	if err != nil {
		return "", err
	}
	var header [4]byte
	if _, err = tmp.ReadAt(header[:], 0); err != nil {
		return "", err
	}
	base := filepath.Join(work, filename(title))
	switch {
	case string(header[:2]) == "PK":
		if err = writeEPUB(tmp, size, base+".epub", rights); err != nil {
			return "", err
		}
		if err = tmp.Close(); err != nil {
			return "", err
		}
		return base + ".epub", os.Remove(tmp.Name())
	case string(header[:]) == "%PDF":
		if err = appendLicense(tmp, size, rights, resource); err != nil {
			return "", err
		}
		if err = tmp.Close(); err != nil {
			return "", err
		}
		return base + ".pdf", os.Rename(tmp.Name(), base+".pdf")
	default:
		return "", errors.New("unknown book format")
	}
}

// Copy raw entries so the mimetype order, compression and encrypted payload
// are preserved. No archive paths are extracted onto the filesystem.
func writeEPUB(source io.ReaderAt, size int64, dest string, rights []byte) error {
	in, err := zip.NewReader(source, size)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600) // #nosec G304 -- filename removes separators and dot names before exclusive creation in private staging.
	if err != nil {
		return err
	}
	defer file.Close()
	out := zip.NewWriter(file)
	const path = "META-INF/rights.xml"
	for _, entry := range in.File {
		if entry.Name != path {
			if err = out.Copy(entry); err != nil {
				return err
			}
		}
	}
	w, err := out.Create(path)
	if err != nil {
		return err
	}
	if _, err = w.Write(rights); err != nil {
		return err
	}
	if err = out.Close(); err != nil {
		return err
	}
	return file.Close()
}

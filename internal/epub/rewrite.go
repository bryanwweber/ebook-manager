package epub

import (
	"archive/zip"
	"context"
	"errors"
	"hash/crc32"
	"io"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/beevik/etree"
)

// Edit specifies the replacement title and its sorting form. An empty
// TitleSort uses the displayed title.
type Edit struct {
	Title, TitleSort string
}

// Rewrite writes a replacement EPUB into an empty, read/write staging file.
// The caller owns both files, discards dst on any error, and is responsible
// for syncing and publishing a successful result. File offsets are unchanged.
func Rewrite(ctx context.Context, src io.ReaderAt, size int64, dst *os.File, edit Edit) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := dst.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != 0 {
		return errors.New("EPUB staging requires an empty regular file")
	}
	if !ValidText(edit.Title) || !ValidText(edit.TitleSort) {
		return errors.New("invalid EPUB title text")
	}
	z, p, err := openPackage(src, size)
	if err != nil {
		return err
	}
	if err := p.setTitle(edit.Title, edit.TitleSort); err != nil {
		return err
	}
	now := time.Now().UTC()
	if p.Version == "3.0" {
		if err := p.setModified(now); err != nil {
			return err
		}
	}

	out := &limitedWriter{ctx, io.NewOffsetWriter(dst, 0), MaxSize}
	if err := p.writeArchive(ctx, z, out, now); err != nil {
		return err
	}
	// zip.Writer.Copy bypasses CRC checks. Reopen the completed archive
	// and verify its identity and every payload before returning success.
	result, updated, err := openPackage(dst, MaxSize-out.remaining)
	if err != nil {
		return err
	}
	if updated.Info != p.Info {
		return errors.New("EPUB package identity changed")
	}
	return checkPayloads(ctx, result)
}

func (p *packageDocument) writeArchive(ctx context.Context, src *zip.Reader, dst io.Writer, now time.Time) error {
	w := zip.NewWriter(dst)
	if err := w.SetComment(src.Comment); err != nil {
		return err
	}
	// A raw header puts the uncompressed MIME type first, with sizes and
	// checksum inline and no timestamp extra field or data descriptor.
	const mime = "application/epub+zip"
	first, err := w.CreateRaw(&zip.FileHeader{
		Name: "mimetype", Method: zip.Store, ReaderVersion: 10, CreatorVersion: 10,
		CRC32: crc32.ChecksumIEEE([]byte(mime)), CompressedSize64: uint64(len(mime)), UncompressedSize64: uint64(len(mime)),
	})
	if err != nil {
		return err
	}
	if _, err := io.WriteString(first, mime); err != nil {
		return err
	}
	for _, f := range src.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Replaced entries won't be covered by the output CRC pass.
		if (f.Name == "mimetype" || f.Name == p.PackagePath) && f.CRC32 == 0 && !validPayload(f) {
			return errInvalidEPUB
		}
		// An empty directory may have a nonempty deflate stream. Copy
		// cannot write those bytes to a ZIP directory.
		if strings.HasSuffix(f.Name, "/") && f.CompressedSize64 != 0 && f.UncompressedSize64 == 0 {
			h := f.FileHeader
			h.Modified = time.Time{}
			if _, err := w.CreateHeader(&h); err != nil {
				return err
			}
			continue
		}
		switch f.Name {
		case "mimetype":
			continue
		case p.PackagePath:
			opf, err := w.CreateHeader(&zip.FileHeader{Name: f.Name, Method: f.Method, Modified: now, Comment: f.Comment})
			if err != nil {
				return err
			}
			// Preserve character references that XML readers would otherwise
			// normalize to different whitespace on the next import.
			p.doc.WriteSettings.CanonicalText = true
			p.doc.WriteSettings.CanonicalAttrVal = true
			if _, err := p.doc.WriteTo(&limitedWriter{ctx, opf, maxXML}); err != nil {
				return err
			}
		default:
			if err := w.Copy(f); err != nil {
				return err
			}
		}
	}
	return w.Close()
}

func (p *packageDocument) setModified(now time.Time) error {
	var modified *etree.Element
	for _, e := range p.metadata.ChildElements() {
		if e.Tag != "meta" || e.NamespaceURI() != opfNS || attribute(e, "property") != "dcterms:modified" || attribute(e, "refines") != "" {
			continue
		}
		if modified != nil || !plainText(e) {
			return errors.New("ambiguous EPUB modification date")
		}
		modified = e
	}
	if modified == nil {
		modified = p.newMeta()
		modified.CreateAttr("property", "dcterms:modified")
	}
	modified.SetText(now.UTC().Format(time.RFC3339))
	return nil
}

// ValidText rejects values that XML serialization would silently replace.
func ValidText(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if (r < 0x20 && r != '\t' && r != '\n' && r != '\r') || r == 0xfffe || r == 0xffff {
			return false
		}
	}
	return true
}

type limitedWriter struct {
	ctx       context.Context
	dst       io.Writer
	remaining int64
}

func (w *limitedWriter) Write(data []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	if int64(len(data)) > w.remaining {
		return 0, errors.New("edited EPUB exceeds size limit")
	}
	n, err := w.dst.Write(data)
	w.remaining -= int64(n)
	return n, err
}

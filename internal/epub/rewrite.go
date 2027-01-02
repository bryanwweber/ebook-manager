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

// Edit replaces the supplied fields. Omit both title strings to keep the title.
// Nil slices preserve existing values and empty slices clear them.
// Omitted sort values default to the corresponding display names.
type Edit struct {
	Title, TitleSort string
	Authors          []Author
	Series           []Series
	ISBNs            []string
}

// Archive keeps the validated package and the original XML for a single edit.
// Keep the source open and unchanged until Rewrite returns.
type Archive struct {
	z *zip.Reader
	p *packageDocument
}

func Open(src io.ReaderAt, size int64) (*Archive, error) {
	z, p, err := openPackage(src, size)
	if err != nil {
		return nil, err
	}
	return &Archive{z, p}, nil
}

func (a *Archive) Info() Info      { return a.p.Info }
func (a *Archive) Fields() []Field { return a.p.values }

// SupplementaryFields excludes the protected publication identifier.
func (a *Archive) SupplementaryFields() []Field {
	primary := attribute(a.p.doc.Root(), "unique-identifier")
	fields := a.Fields()
	for i, f := range fields {
		if f.ID == primary {
			return append(fields[:i:i], fields[i+1:]...)
		}
	}
	return fields
}

// Rewrite writes a replacement EPUB into an empty, read/write staging file
// and returns the verified package identity.
// The caller owns both files, discards dst on any error, and is responsible
// for syncing and publishing a successful result. File offsets are unchanged.
func Rewrite(ctx context.Context, src io.ReaderAt, size int64, dst *os.File, edit Edit) (Info, error) {
	if err := ctx.Err(); err != nil {
		return Info{}, err
	}
	a, err := Open(src, size)
	if err != nil {
		return Info{}, err
	}
	return a.Rewrite(ctx, dst, edit)
}

// Rewrite consumes the inspected package, including on failure.
func (a *Archive) Rewrite(ctx context.Context, dst *os.File, edit Edit) (Info, error) {
	p := a.p
	a.p = nil
	if p == nil {
		return Info{}, errors.New("EPUB edit already attempted")
	}
	if edit.Title == "" && edit.TitleSort == "" && edit.Authors == nil && edit.Series == nil && edit.ISBNs == nil {
		return Info{}, errors.New("empty EPUB edit")
	}
	info, err := dst.Stat()
	if err != nil {
		return Info{}, err
	}
	if !info.Mode().IsRegular() || info.Size() != 0 {
		return Info{}, errors.New("EPUB staging requires an empty regular file")
	}
	if !ValidText(edit.Title) || !ValidText(edit.TitleSort) {
		return Info{}, errors.New("invalid EPUB title text")
	}
	if edit.Title != "" || edit.TitleSort != "" {
		if edit.Title != strings.TrimSpace(edit.Title) {
			return Info{}, errors.New("untrimmed EPUB title")
		}
		if err := p.setTitle(edit.Title, edit.TitleSort); err != nil {
			return Info{}, err
		}
	}
	if edit.Authors != nil {
		if err := p.setAuthors(edit.Authors); err != nil {
			return Info{}, err
		}
	}
	if edit.Series != nil {
		if err := p.setSeries(edit.Series); err != nil {
			return Info{}, err
		}
	}
	if edit.ISBNs != nil {
		if err := p.editISBNs(edit.ISBNs, true); err != nil {
			return Info{}, err
		}
	}
	now := time.Now().UTC()
	if p.Version == "3.0" {
		if err := p.setModified(now); err != nil {
			return Info{}, err
		}
	}

	out := &limitedWriter{ctx, io.NewOffsetWriter(dst, 0), MaxSize}
	if err := p.writeArchive(ctx, a.z, out, now); err != nil {
		return Info{}, err
	}
	// zip.Writer.Copy bypasses CRC checks. Reopen the completed archive
	// and verify its identity and every payload before returning success.
	result, updated, err := openPackage(dst, MaxSize-out.remaining)
	if err != nil {
		return Info{}, err
	}
	if updated.Info != p.Info {
		return Info{}, errors.New("EPUB package identity changed")
	}
	if err := checkPayloads(ctx, result); err != nil {
		return Info{}, err
	}
	return updated.Info, nil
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
			// CreateHeader streams with a data descriptor. Java's streaming
			// ZIP reader only accepts descriptors on deflated entries.
			opf, err := w.CreateHeader(&zip.FileHeader{Name: f.Name, Method: zip.Deflate, Modified: now, Comment: f.Comment})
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
	// EPUB vocabulary prefixes are declared on the package independently
	// of XML namespaces. An explicit binding overrides the reserved one.
	const terms = "http://purl.org/dc/terms/"
	bindings := make(map[string]string)
	prefix := "dcterms"
	parts := strings.Fields(attribute(p.doc.Root(), "prefix"))
	for len(parts) > 0 {
		key, ok := strings.CutSuffix(parts[0], ":")
		if !ok || key == "" || len(parts) < 2 || bindings[key] != "" {
			return errors.New("ambiguous EPUB vocabulary prefixes")
		}
		bindings[key] = parts[1]
		if parts[1] == terms {
			prefix = key
		}
		parts = parts[2:]
	}
	if bindings["dcterms"] == "" {
		bindings["dcterms"] = terms
	}
	if bindings[prefix] != terms {
		return errors.New("no safe EPUB modification date prefix")
	}
	var modified *etree.Element
	for _, e := range p.metadata.ChildElements() {
		key, name, _ := strings.Cut(attribute(e, "property"), ":")
		if e.Tag != "meta" || e.NamespaceURI() != opfNS || bindings[key] != terms || name != "modified" || attribute(e, "refines") != "" {
			continue
		}
		if modified != nil || !plainText(e) {
			return errors.New("ambiguous EPUB modification date")
		}
		modified = e
	}
	if modified == nil {
		modified = p.newMeta()
		modified.CreateAttr("property", prefix+":modified")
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

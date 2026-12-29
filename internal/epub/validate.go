package epub

import (
	"archive/zip"
	"context"
	"encoding/xml"
	"errors"
	"hash/crc32"
	"io"
	"io/fs"
	"net/url"
	"path"
	"strings"
)

const MaxSize = 512 << 20

var (
	errInvalidEPUB   = errors.New("invalid or corrupt EPUB")
	errProtectedEPUB = errors.New("encrypted or rights-managed EPUB is unsupported for direct import")
)

// Validate checks direct imports before publication. Only return safe
// diagnostics, since archive and XML errors can include document contents.
func Validate(ctx context.Context, r io.ReaderAt, size int64) error {
	z, err := zip.NewReader(r, size)
	if err != nil {
		return errInvalidEPUB
	}
	if err := checkStructure(z); err != nil {
		return err
	}
	return checkPayloads(ctx, z)
}

func checkPayloads(ctx context.Context, z *zip.Reader) error {
	// Read to EOF to check decompression and CRC even for non-metadata files.
	for _, f := range z.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !validPayload(f) {
			return errInvalidEPUB
		}
	}
	return ctx.Err()
}

func validPayload(f *zip.File) bool {
	in, err := f.Open()
	if err != nil {
		return false
	}
	defer in.Close()
	// archive/zip may treat a zero CRC as absent. Check it explicitly
	// without hashing ordinary files twice.
	if f.CRC32 == 0 && f.UncompressedSize64 != 0 {
		sum := crc32.NewIEEE()
		_, err := io.Copy(sum, in)
		return err == nil && sum.Sum32() == 0
	}
	_, err = io.Copy(io.Discard, in)
	return err == nil
}

// checkStructure checks the archive and reading order without inflating all
// chapters and resources. Publication still requires the full CRC pass above.
func checkStructure(z *zip.Reader) error {
	if len(z.File) > 65536 {
		return errors.New("too many EPUB entries")
	}
	files := make(map[string]*zip.File, len(z.File))
	remaining := uint64(1 << 30)
	for _, f := range z.File {
		if f.Flags&1 != 0 || f.Name == "META-INF/license.lcpl" || f.Name == "META-INF/rights.xml" {
			return errProtectedEPUB
		}
		if !fs.ValidPath(strings.TrimSuffix(f.Name, "/")) || files[f.Name] != nil {
			return errInvalidEPUB
		}
		files[f.Name] = f
		if f.UncompressedSize64 > remaining {
			return errors.New("expanded EPUB exceeds size limit")
		}
		remaining -= f.UncompressedSize64
	}
	mime := files["mimetype"]
	if mime == nil || mime.UncompressedSize64 != uint64(len("application/epub+zip")) {
		return errInvalidEPUB
	}
	data, err := fs.ReadFile(z, "mimetype")
	if err != nil || string(data) != "application/epub+zip" {
		return errInvalidEPUB
	}
	pkg, err := ReadPackage(z)
	if err != nil || len(pkg.Spine) == 0 {
		return errInvalidEPUB
	}
	items := make(map[string]bool)
	fonts := make(map[string]bool)
	for _, item := range pkg.Items {
		u, err := url.Parse(item.Href)
		if err != nil || u.IsAbs() || u.Host != "" || path.IsAbs(u.Path) {
			continue
		}
		name := path.Join(path.Dir(pkg.Path), u.Path)
		if f := files[name]; f != nil && f.UncompressedSize64 > 0 {
			items[item.ID] = true
			if strings.HasPrefix(item.MediaType, "font/") || strings.HasPrefix(item.MediaType, "application/font-") || strings.HasPrefix(item.MediaType, "application/x-font-") || item.MediaType == "application/vnd.ms-opentype" {
				fonts[name] = true
			}
		}
	}
	for _, ref := range pkg.Spine {
		if ref.IDRef == "" || !items[ref.IDRef] {
			return errInvalidEPUB
		}
	}
	if files["META-INF/encryption.xml"] != nil && !onlyObfuscatedFonts(z, fonts) {
		return errProtectedEPUB
	}
	return nil
}

func onlyObfuscatedFonts(z *zip.Reader, fonts map[string]bool) bool {
	var manifest struct {
		XMLName xml.Name `xml:"encryption"`
		Entries []struct {
			XMLName xml.Name
			Method  struct {
				Algorithm string `xml:"Algorithm,attr"`
			} `xml:"EncryptionMethod"`
			Reference struct {
				URI string `xml:"URI,attr"`
			} `xml:"CipherData>CipherReference"`
		} `xml:",any"`
	}
	if readXML(z, "META-INF/encryption.xml", &manifest) != nil {
		return false
	}
	for _, entry := range manifest.Entries {
		name, err := url.PathUnescape(entry.Reference.URI)
		if err != nil || entry.XMLName.Local != "EncryptedData" || !fonts[name] {
			return false
		}
		switch entry.Method.Algorithm {
		case "http://www.idpf.org/2008/embedding", "http://ns.adobe.com/pdf/enc#RC":
		default:
			return false
		}
	}
	return true
}

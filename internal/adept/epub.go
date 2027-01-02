// SPDX-License-Identifier: GPL-3.0-only
// Adapted from DeDRM's ineptepub.py. See NOTICE.

package adept

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"io"
	"net/url"
	"strings"

	"github.com/beevik/etree"
	"github.com/bryanwweber/ebook-manager/internal/epub"
)

const (
	encryptionPath = "META-INF/encryption.xml"
	xmlEnc         = "http://www.w3.org/2001/04/xmlenc#"
	uncompressed   = ns + "/xmlenc#aes128-cbc-uncompressed"
)

func readEntry(entry *zip.File, limit int64) ([]byte, error) {
	if limit < 0 || entry.UncompressedSize64 > uint64(limit) {
		return nil, ErrProcessing
	}
	r, err := entry.Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(r) // #nosec G110 -- archive/zip rejects output beyond the checked entry size.
}

// Remove only ADEPT entries. Readers still need the original declarations
// for independently obfuscated fonts and other non-ADEPT resources.
func encryptionManifest(entry *zip.File, files map[string]*zip.File) (map[string]bool, []byte, error) {
	data, err := readEntry(entry, 8<<20)
	if err != nil {
		return nil, nil, err
	}
	doc := etree.NewDocument()
	doc.ReadSettings.ValidateInput = true
	if err := doc.ReadFromBytes(bytes.TrimSpace(data)); err != nil {
		return nil, nil, err
	}
	root := doc.Root()
	if root == nil || root.Tag != "encryption" {
		return nil, nil, ErrProcessing
	}
	encrypted := make(map[string]bool)
	for _, node := range root.ChildElements() {
		if node.Tag != "EncryptedData" || node.NamespaceURI() != xmlEnc {
			continue
		}
		method := node.SelectElement("EncryptionMethod")
		ref := node.FindElement("./CipherData/CipherReference")
		if method == nil || ref == nil {
			return nil, nil, ErrProcessing
		}
		algo := method.SelectAttrValue("Algorithm", "")
		if algo != xmlEnc+"aes128-cbc" && algo != uncompressed {
			if strings.HasPrefix(algo, ns+"/") {
				return nil, nil, ErrProcessing
			}
			continue
		}
		name := ref.SelectAttrValue("URI", "")
		if files[name] == nil {
			name, err = url.PathUnescape(name)
		}
		if _, duplicate := encrypted[name]; err != nil || duplicate || files[name] == nil || name == "" {
			return nil, nil, ErrProcessing
		}
		encrypted[name] = algo != uncompressed
		root.RemoveChild(node)
	}
	if len(root.ChildElements()) == 0 {
		return encrypted, nil, nil
	}
	remaining, err := doc.WriteToBytes()
	return encrypted, remaining, err
}

func (b *licensedBook) decryptEPUB(ctx context.Context, in io.ReaderAt, size int64, dest io.Writer) error {
	z, err := zip.NewReader(in, size)
	if err != nil {
		return err
	}
	files := make(map[string]*zip.File)
	for _, f := range z.File {
		if files[f.Name] != nil {
			return ErrProcessing
		}
		files[f.Name] = f
	}
	var encrypted map[string]bool
	var remaining []byte
	var block cipher.Block
	if manifest := files[encryptionPath]; manifest != nil {
		encrypted, remaining, err = encryptionManifest(manifest, files)
		if err != nil {
			return err
		}
		if len(encrypted) > 0 {
			key, err := b.bookKey()
			if err != nil || len(key) != aes.BlockSize {
				return ErrProcessing
			}
			block, err = aes.NewCipher(key)
			if err != nil {
				return err
			}
		}
	}
	out := zip.NewWriter(dest)
	// EPUB requires an uncompressed mimetype as the first ZIP member.
	if mime := files["mimetype"]; mime != nil {
		data, err := readEntry(mime, 1024)
		if err != nil {
			return err
		}
		w, err := out.CreateHeader(&zip.FileHeader{Name: mime.Name, Method: zip.Store})
		if err != nil {
			return err
		}
		if _, err := w.Write(data); err != nil {
			return err
		}
	}
	remainingBytes := int64(epub.MaxExpandedSize)
	for _, f := range z.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		switch f.Name {
		case "mimetype", "META-INF/rights.xml":
			continue
		case encryptionPath:
			if len(remaining) != 0 {
				w, err := out.Create(f.Name)
				if err != nil {
					return err
				}
				if _, err := w.Write(remaining); err != nil {
					return err
				}
			}
		default:
			if inflate, ok := encrypted[f.Name]; ok {
				if err := decryptEntry(out, f, block, inflate, &remainingBytes); err != nil {
					return err
				}
				delete(encrypted, f.Name)
			} else if err := out.Copy(f); err != nil {
				return err
			}
		}
	}
	if len(encrypted) != 0 {
		return ErrProcessing
	}
	return out.Close()
}

func decryptEntry(out *zip.Writer, f *zip.File, block cipher.Block, inflate bool, remaining *int64) error {
	data, err := readEntry(f, 256<<20)
	if err != nil || len(data) < aes.BlockSize {
		return ErrProcessing
	}
	data, err = decryptCBC(block, data[:aes.BlockSize], data[aes.BlockSize:])
	if err != nil {
		return err
	}
	header := f.FileHeader
	header.Method = zip.Deflate
	w, err := out.CreateHeader(&header)
	if err != nil {
		return err
	}
	if inflate {
		r := flate.NewReader(bytes.NewReader(data))
		defer r.Close()
		// Some distributors use the ordinary algorithm URI for uncompressed data.
		n, err := copyExpanded(w, r, remaining)
		if _, corrupt := err.(flate.CorruptInputError); !corrupt || n != 0 {
			return err
		}
	}
	_, err = copyExpanded(w, bytes.NewReader(data), remaining)
	return err
}

// Share one expansion budget across all encrypted resources. A byte past
// the limit distinguishes excess output from a stream ending exactly at it.
func copyExpanded(w io.Writer, r io.Reader, remaining *int64) (int64, error) {
	n, err := io.Copy(w, io.LimitReader(r, *remaining+1))
	if n > *remaining {
		return n, ErrProcessing
	}
	*remaining -= n
	return n, err
}

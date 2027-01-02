// SPDX-License-Identifier: GPL-3.0-only
// EBX key handling adapted from DeDRM's ineptpdf.py. See NOTICE.

package adept

import (
	"bufio"
	"context"
	"crypto/cipher"
	"crypto/md5" // #nosec G501 -- Legacy EBX PDF object keys require MD5.
	"crypto/rc4" // #nosec G503 -- Existing EBX PDFs use RC4.
	"encoding/binary"
	"fmt"
	"io"

	"github.com/benoitkugler/pdf/reader/parser"
)

type pdfKey struct {
	key []byte
	v3  bool
}

func (b *licensedBook) pdfKey(dict parser.Dict) (pdfKey, error) {
	key, err := b.bookKey()
	if err != nil {
		return pdfKey{}, err
	}
	v3 := dict["V"] == parser.Integer(3)
	if bits, ok := dict["Length"].(parser.Integer); ok && bits != 0 {
		if bits < 40 || bits > 128 || bits%8 != 0 {
			return pdfKey{}, errPDF
		}
		// Some distributors prefix the session key with its algorithm version.
		if len(key) == int(bits)/8+1 {
			v3, key = key[0] == 3, key[1:]
		}
		if len(key) != int(bits)/8 {
			return pdfKey{}, errPDF
		}
	}
	if len(key) < 5 || len(key) > 16 {
		return pdfKey{}, errPDF
	}
	return pdfKey{key, v3}, nil
}

func (k pdfKey) objectKey(id, gen int) []byte {
	h := md5.New() // #nosec G401 -- MD5 is specified by the legacy PDF object key format.
	h.Write(k.key)
	if k.v3 {
		id ^= 0x3569ac
		gen ^= 0xca96
		h.Write([]byte{byte(id), byte(gen), byte(id >> 8), byte(gen >> 8), byte(id >> 16), 's', 'A', 'l', 'T'}) // #nosec G115 -- The format intentionally selects individual low bytes of the object and generation numbers.
	} else {
		h.Write([]byte{byte(id), byte(id >> 8), byte(id >> 16), byte(gen), byte(gen >> 8)}) // #nosec G115 -- The PDF format uses only three object bytes and two generation bytes.
	}
	return h.Sum(nil)[:min(len(k.key)+5, md5.Size)]
}

// Every string and stream starts a new RC4 cipher with the object's key.
// Strings inside an object stream are decrypted with the stream as a whole.
func decryptStrings(obj parser.Object, key []byte) parser.Object {
	switch v := obj.(type) {
	case parser.Dict:
		for name, item := range v {
			v[name] = decryptStrings(item, key)
		}
	case parser.Array:
		for i, item := range v {
			v[i] = decryptStrings(item, key)
		}
	case parser.StringLiteral, parser.HexLiteral:
		var data []byte
		if s, ok := v.(parser.StringLiteral); ok {
			data = []byte(s)
		} else {
			data = []byte(v.(parser.HexLiteral))
		}
		c, _ := rc4.NewCipher(key) // #nosec G405 -- Read existing RC4-encrypted PDF strings.
		c.XORKeyStream(data, data)
		return parser.HexLiteral(data)
	}
	return obj
}

func (p *pdfSource) object(id int) (parser.Object, int64, error) {
	if id <= 0 || id >= len(p.refs) {
		return nil, 0, errPDF
	}
	ref := p.refs[id]
	if ref.kind != 1 || ref.offset <= 0 || ref.offset >= p.size {
		return nil, 0, errPDF
	}
	t := p.tokens(ref.offset)
	n, gen, err := objectHeader(t)
	if err != nil || n != id || gen != ref.gen {
		return nil, 0, errPDF
	}
	obj, err := parser.NewParserFromTokenizer(t).ParseObject()
	if err != nil {
		return nil, 0, err
	}
	tag, _ := t.NextToken()
	if tag.IsOther("stream") {
		if _, ok := obj.(parser.Dict); !ok {
			return nil, 0, errPDF
		}
		return obj, ref.offset + int64(t.StreamPosition()), nil
	}
	if !tag.IsOther("endobj") {
		return nil, 0, errPDF
	}
	return obj, 0, nil
}

func (p *pdfSource) writeStream(out io.Writer, pos int64, dict parser.Dict, key []byte) error {
	length := dict["Length"]
	if ref, ok := length.(parser.IndirectRef); ok {
		var err error
		length, _, err = p.object(ref.ObjectNumber)
		if err != nil {
			return err
		}
	}
	n, ok := length.(parser.Integer)
	if !ok || n < 0 || int64(n) > p.size-pos {
		return errPDF
	}
	end, _ := p.tokens(pos + int64(n)).NextToken()
	if !end.IsOther("endstream") {
		return errPDF
	}
	c, err := rc4.NewCipher(key) // #nosec G405 -- Read existing RC4-encrypted PDF streams.
	if err != nil {
		return err
	}
	if _, err := io.WriteString(out, "\nstream\n"); err != nil {
		return err
	}
	r := cipher.StreamReader{S: c, R: io.NewSectionReader(p, pos, int64(n))}
	if _, err := io.CopyN(out, r, int64(n)); err != nil {
		return err
	}
	_, err = io.WriteString(out, "\nendstream")
	return err
}

type pdfWriter struct {
	buf    *bufio.Writer
	offset int64
}

func (w *pdfWriter) Write(data []byte) (int, error) {
	n, err := w.buf.Write(data)
	w.offset += int64(n)
	return n, err
}

func (w *pdfWriter) WriteString(data string) (int, error) {
	n, err := w.buf.WriteString(data)
	w.offset += int64(n)
	return n, err
}

func (b *licensedBook) decryptPDF(ctx context.Context, in io.ReaderAt, size int64, dest io.Writer) error {
	tr, pos, err := trailer(in, size)
	if err != nil {
		return err
	}
	if tr["Encrypt"] == nil {
		_, err := io.Copy(dest, io.NewSectionReader(in, 0, size))
		return err
	}
	enc, ok := tr["Encrypt"].(parser.IndirectRef)
	count, valid := tr["Size"].(parser.Integer)
	root, hasRoot := tr["Root"].(parser.IndirectRef)
	if !ok || !valid || !hasRoot || count <= 0 || count > 2_000_000 || int64(count) > size ||
		root.ObjectNumber <= 0 || root.ObjectNumber >= int(count) {
		return errPDF
	}
	p := pdfSource{in, size, make([]xrefEntry, count)}
	if err := p.readRefs(pos); err != nil {
		return err
	}
	obj, _, err := p.object(enc.ObjectNumber)
	dict, ok := obj.(parser.Dict)
	if err != nil || !ok || dict["Filter"] != parser.Name("EBX_HANDLER") || p.refs[root.ObjectNumber].kind <= 0 {
		return errPDF
	}
	key, err := b.pdfKey(dict)
	if err != nil {
		return err
	}

	w := &pdfWriter{buf: bufio.NewWriter(dest)}
	if _, err := w.WriteString("%PDF-1.7\n%\xe2\xe3\xcf\xd3\n"); err != nil {
		return err
	}
	refs := make([]xrefEntry, len(p.refs)+1)
	for id, ref := range p.refs {
		if err := ctx.Err(); err != nil {
			return err
		}
		if id == enc.ObjectNumber || ref.kind <= 0 {
			continue
		}
		if ref.kind == 2 {
			if ref.offset <= 0 || ref.offset >= int64(len(p.refs)) || p.refs[ref.offset].kind != 1 {
				return errPDF
			}
			refs[id] = ref
			continue
		}
		obj, stream, err := p.object(id)
		if err != nil {
			return err
		}
		dict, _ := obj.(parser.Dict)
		if dict["Type"] == parser.Name("XRef") || dict["Linearized"] != nil {
			continue
		}
		refs[id] = xrefEntry{1, w.offset, ref.gen}
		objKey := key.objectKey(id, ref.gen)
		fmt.Fprintf(w, "%d %d obj\n%s", id, ref.gen, decryptStrings(obj, objKey).Write(nil, 0))
		if stream != 0 {
			if err := p.writeStream(w, stream, dict, objKey); err != nil {
				return err
			}
		}
		if _, err := w.WriteString("\nendobj\n"); err != nil {
			return err
		}
	}
	return w.finish(tr, refs)
}

// Emit one new cross-reference stream. No prior revisions, license dictionary
// or encrypted payloads are copied into the published PDF.
func (w *pdfWriter) finish(tr parser.Dict, refs []xrefEntry) error {
	start := w.offset
	id := len(refs) - 1
	refs[id] = xrefEntry{1, start, 0}
	refs[0].gen = 65535
	dict := parser.Dict{
		"Type": parser.Name("XRef"), "Root": tr["Root"], "Size": parser.Integer(len(refs)),
		"W":      parser.Array{parser.Integer(1), parser.Integer(8), parser.Integer(2)},
		"Length": parser.Integer(11 * len(refs)),
	}
	for _, field := range []parser.Name{"Info", "ID"} {
		if tr[field] != nil {
			dict[field] = tr[field]
		}
	}
	fmt.Fprintf(w, "%d 0 obj\n%s\nstream\n", id, dict.Write(nil, 0))
	var row [11]byte
	for _, ref := range refs {
		if ref.kind < 0 || ref.kind > 2 || ref.gen < 0 || ref.gen > 65535 {
			return errPDF
		}
		row[0] = byte(ref.kind)
		binary.BigEndian.PutUint64(row[1:], uint64(ref.offset))
		binary.BigEndian.PutUint16(row[9:], uint16(ref.gen))
		if _, err := w.Write(row[:]); err != nil {
			return err
		}
	}
	fmt.Fprintf(w, "\nendstream\nendobj\nstartxref\n%d\n%%%%EOF\n", start)
	return w.buf.Flush()
}

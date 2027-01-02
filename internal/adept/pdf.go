package adept

import (
	"bytes"
	"compress/flate"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"

	"github.com/benoitkugler/pdf/reader/parser"
)

var (
	errPDF    = errors.New("invalid encrypted PDF")
	startXRef = regexp.MustCompile(`startxref\s+(\d+)\s+%%EOF\s*$`)
)

func dictionary(data []byte) (parser.Dict, error) {
	obj, err := parser.ParseObject(data)
	if err != nil {
		return nil, err
	}
	dict, ok := obj.(parser.Dict)
	if !ok {
		return nil, errPDF
	}
	return dict, nil
}

// Read the last trailer, either following an xref table or in an xref stream.
func trailer(r io.ReaderAt, size int64) (parser.Dict, int64, error) {
	tail := make([]byte, min(size, 1<<20))
	if _, err := r.ReadAt(tail, size-int64(len(tail))); err != nil {
		return nil, 0, err
	}
	match := startXRef.FindSubmatch(tail)
	if match == nil {
		return nil, 0, errPDF
	}
	prev, err := strconv.Atoi(string(match[1]))
	offset := int64(prev)
	if err != nil || offset >= size {
		return nil, 0, errPDF
	}
	buf := make([]byte, min(size-offset, 1<<20))
	if _, err = r.ReadAt(buf, offset); err != nil {
		return nil, 0, err
	}
	classic := bytes.HasPrefix(bytes.TrimSpace(buf), []byte("xref"))
	if classic {
		pos := bytes.LastIndex(tail, []byte("trailer"))
		if pos < 0 {
			return nil, 0, errPDF
		}
		buf = tail[pos+len("trailer"):]
	} else {
		pos := bytes.Index(buf, []byte("<<"))
		if pos < 0 {
			return nil, 0, errPDF
		}
		buf = buf[pos:]
	}
	dict, err := dictionary(buf)
	if !classic && (dict["Type"] != parser.Name("XRef") || dict["ID"] == nil) {
		return nil, 0, errPDF
	}
	return dict, offset, err
}

func encryptionDict(r io.ReaderAt, size int64, ref parser.IndirectRef) (parser.Dict, error) {
	// An encryption dictionary cannot itself be encrypted or in an object
	// stream. Look for its most recent definition, with overlapping windows.
	header := regexp.MustCompile(fmt.Sprintf(`(?:^|\s)%d\s+%d\s+obj\s*<<`, ref.ObjectNumber, ref.GenerationNumber))
	buf := make([]byte, 1<<20)
	for end := size; end > 0; {
		start := max(0, end-int64(len(buf)))
		block := buf[:end-start]
		if _, err := r.ReadAt(block, start); err != nil {
			return nil, err
		}
		matches := header.FindAllIndex(block, -1)
		if len(matches) > 0 {
			pos := start + int64(matches[len(matches)-1][1]) - 2
			data := buf[:min(size-pos, int64(len(buf)))]
			if _, err := r.ReadAt(data, pos); err != nil {
				return nil, err
			}
			dict, err := dictionary(data)
			if err != nil || dict["Filter"] != parser.Name("EBX_HANDLER") {
				return nil, errPDF
			}
			return dict, nil
		}
		if start == 0 {
			break
		}
		end = start + 128
	}
	return nil, errPDF
}

// Append an incremental update. The encrypted pages and previous cross
// references remain intact, including the file ID used by authorized readers.
func appendLicense(file *os.File, size int64, rights []byte, resource string) error {
	tr, prev, err := trailer(file, size)
	if err != nil {
		return err
	}
	if tr["Encrypt"] == nil {
		return nil
	}
	ref, ok := tr["Encrypt"].(parser.IndirectRef)
	count, valid := tr["Size"].(parser.Integer)
	if !ok || !valid || ref.ObjectNumber <= 0 || ref.GenerationNumber < 0 || ref.GenerationNumber > 65535 || count <= parser.Integer(ref.ObjectNumber) || resource == "" {
		return errPDF
	}
	dict, err := encryptionDict(file, size, ref)
	if err != nil {
		return err
	}
	var compressed bytes.Buffer
	z, err := flate.NewWriter(&compressed, flate.DefaultCompression)
	if err != nil {
		return err
	}
	if _, err = z.Write(rights); err != nil {
		return err
	}
	if err = z.Close(); err != nil {
		return err
	}
	dict["EBX_BOOKID"] = parser.StringLiteral(resource)
	dict["ADEPT_LICENSE"] = parser.StringLiteral(base64.StdEncoding.EncodeToString(compressed.Bytes()))
	var update bytes.Buffer
	fmt.Fprintf(&update, "\n%d %d obj\n%s\nendobj\n", ref.ObjectNumber, ref.GenerationNumber, dict.Write(nil, 0))
	xref := size + int64(update.Len())
	tr["Prev"] = parser.Integer(prev)
	if tr["Type"] == parser.Name("XRef") {
		rows := []byte{}
		for _, row := range []struct {
			offset int64
			gen    uint16
		}{{size + 1, uint16(ref.GenerationNumber)}, {xref, 0}} {
			rows = append(rows, 1)
			rows = binary.BigEndian.AppendUint64(rows, uint64(row.offset))
			rows = binary.BigEndian.AppendUint16(rows, row.gen)
		}
		delete(tr, "Filter")
		delete(tr, "DecodeParms")
		tr["Length"] = parser.Integer(len(rows))
		tr["Size"] = count + 1
		tr["W"] = parser.Array{parser.Integer(1), parser.Integer(8), parser.Integer(2)}
		tr["Index"] = parser.Array{parser.Integer(ref.ObjectNumber), parser.Integer(1), count, parser.Integer(1)}
		fmt.Fprintf(&update, "%d 0 obj\n%s\nstream\n", count, tr.Write(nil, 0))
		update.Write(rows)
		update.WriteString("\nendstream\nendobj\n")
	} else {
		fmt.Fprintf(&update, "xref\n%d 1\n%010d %05d n\r\ntrailer\n%s\n", ref.ObjectNumber, size+1, ref.GenerationNumber, tr.Write(nil, 0))
	}
	fmt.Fprintf(&update, "startxref\n%d\n%%%%EOF\n", xref)
	_, err = file.WriteAt(update.Bytes(), size)
	return err
}

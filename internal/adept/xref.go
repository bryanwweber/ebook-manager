package adept

import (
	"encoding/binary"
	"io"
	"math"
	"strconv"

	"github.com/benoitkugler/pdf/reader/parser"
	"github.com/benoitkugler/pdf/reader/streams"
	tok "github.com/benoitkugler/pstokenizer"
)

// Type 1 records carry a byte offset and generation. Type 2 records identify
// the containing object stream and index, which survive decryption unchanged.
type xrefEntry struct {
	kind   int
	offset int64
	gen    int
}

type pdfSource struct {
	io.ReaderAt
	size int64
	refs []xrefEntry
}

func (p *pdfSource) tokens(pos int64) *tok.Tokenizer {
	return tok.NewTokenizerFromReader(io.NewSectionReader(p, pos, p.size-pos))
}

func nextInt(t *tok.Tokenizer) (int, error) {
	v, err := t.NextToken()
	if err != nil || v.Kind != tok.Integer {
		return 0, errPDF
	}
	return strconv.Atoi(string(v.Value))
}

func objectHeader(t *tok.Tokenizer) (int, int, error) {
	n, err := nextInt(t)
	if err != nil {
		return 0, 0, err
	}
	gen, err := nextInt(t)
	tag, _ := t.NextToken()
	if err != nil || !tag.IsOther("obj") {
		return 0, 0, errPDF
	}
	return n, gen, nil
}

// Follow incremental updates newest first, including the licensing update.
// A free entry also supersedes all older definitions of the object.
func (p *pdfSource) readRefs(pos int64) error {
	seen := make(map[int64]bool)
	for {
		if pos < 0 || pos >= p.size || seen[pos] {
			return errPDF
		}
		seen[pos] = true
		t := p.tokens(pos)
		first, _ := t.PeekToken()
		var tr parser.Dict
		var err error
		if first.IsOther("xref") {
			tr, err = p.readTable(t)
		} else {
			tr, err = p.readStream(t, pos)
		}
		if err != nil {
			return err
		}
		if tr["Prev"] == nil {
			return nil
		}
		prev, ok := tr["Prev"].(parser.Integer)
		if !ok {
			return errPDF
		}
		pos = int64(prev)
	}
}

func (p *pdfSource) readTable(t *tok.Tokenizer) (parser.Dict, error) {
	_, _ = t.NextToken() // xref already peeked
	for {
		tag, _ := t.PeekToken()
		if tag.IsOther("trailer") {
			_, _ = t.NextToken() // trailer already peeked
			obj, err := parser.NewParserFromTokenizer(t).ParseObject()
			tr, ok := obj.(parser.Dict)
			if err != nil || !ok || tr["XRefStm"] != nil {
				return nil, errPDF
			}
			return tr, nil
		}
		start, err := nextInt(t)
		if err != nil || start < 0 {
			return nil, errPDF
		}
		count, err := nextInt(t)
		if err != nil || count < 0 || start > len(p.refs)-count {
			return nil, errPDF
		}
		for i := start; i < start+count; i++ {
			off, err := nextInt(t)
			if err != nil || off < 0 {
				return nil, errPDF
			}
			gen, err := nextInt(t)
			flag, _ := t.NextToken()
			if err != nil || gen < 0 || gen > 65535 || !(flag.IsOther("n") || flag.IsOther("f")) {
				return nil, errPDF
			}
			if p.refs[i].kind == 0 {
				p.refs[i].kind = -1
				if flag.IsOther("n") {
					p.refs[i] = xrefEntry{1, int64(off), gen}
				}
			}
		}
	}
}

func (p *pdfSource) readStream(t *tok.Tokenizer, pos int64) (parser.Dict, error) {
	if _, _, err := objectHeader(t); err != nil {
		return nil, err
	}
	obj, err := parser.NewParserFromTokenizer(t).ParseObject()
	tr, ok := obj.(parser.Dict)
	tag, _ := t.NextToken()
	if err != nil || !ok || tr["Type"] != parser.Name("XRef") || !tag.IsOther("stream") {
		return nil, errPDF
	}
	pos += int64(t.StreamPosition())
	length, ok := tr["Length"].(parser.Integer)
	widths, _ := tr["W"].(parser.Array)
	if !ok || length < 0 || int64(length) > p.size-pos || len(widths) != 3 {
		return nil, errPDF
	}
	var w [3]int
	for i, field := range widths {
		n, ok := field.(parser.Integer)
		if !ok || n < 0 || n > 8 {
			return nil, errPDF
		}
		w[i] = int(n)
	}
	index := parser.Array{parser.Integer(0), tr["Size"]}
	if tr["Index"] != nil {
		index, _ = tr["Index"].(parser.Array)
	}
	if len(index) == 0 || len(index)%2 != 0 || w[1] == 0 {
		return nil, errPDF
	}
	filters, err := parser.ParseDirectFilters(tr["Filter"], tr["DecodeParms"])
	if err != nil {
		return nil, err
	}
	for _, f := range filters {
		// Xref rows contain byte fields, never image samples. Reject invalid
		// prediction dimensions before invoking the general PDF filter decoder.
		if f.Name != "FlateDecode" && f.Name != "LZWDecode" {
			return nil, errPDF
		}
		if cols, ok := f.DecodeParms["Columns"]; ok && (cols < 1 || cols > 24) {
			return nil, errPDF
		}
		if colors, ok := f.DecodeParms["Colors"]; ok && colors != 1 {
			return nil, errPDF
		}
		if bits, ok := f.DecodeParms["BitsPerComponent"]; ok && bits != 8 {
			return nil, errPDF
		}
	}
	r, err := streams.DecodeFilters(filters, io.NewSectionReader(p, pos, int64(length)))
	if err != nil {
		return nil, err
	}
	for i := 0; i < len(index); i += 2 {
		start, ok1 := index[i].(parser.Integer)
		count, ok2 := index[i+1].(parser.Integer)
		if !ok1 || !ok2 || start < 0 || count < 0 || int(start) > len(p.refs)-int(count) {
			return nil, errPDF
		}
		for j := start; j < start+count; j++ {
			fields := [3]uint64{1, 0, 0}
			for k, width := range w {
				if width > 0 {
					var buf [8]byte
					if _, err := io.ReadFull(r, buf[8-width:]); err != nil {
						return nil, err
					}
					fields[k] = binary.BigEndian.Uint64(buf[:])
				}
			}
			typ, offset, gen := fields[0], fields[1], fields[2]
			if typ > 2 || p.size < 0 || offset > math.MaxInt64 || int64(offset) > p.size || gen > 65535 {
				return nil, errPDF
			}
			if p.refs[j].kind == 0 {
				kind := int(typ)
				if kind == 0 {
					kind = -1
				}
				p.refs[j] = xrefEntry{kind, int64(offset), int(gen)}
			}
		}
	}
	return tr, nil
}

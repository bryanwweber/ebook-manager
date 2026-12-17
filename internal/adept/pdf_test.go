package adept

import (
	"bytes"
	"compress/flate"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/benoitkugler/pdf/reader/parser"
)

func TestPDFLicense(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprint("stream=", stream), func(t *testing.T) {
			f, err := os.Create(filepath.Join(t.TempDir(), "book.pdf"))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			data, prev := samplePDF(stream)
			if _, err = f.WriteString(data); err != nil {
				t.Fatal(err)
			}
			rights := []byte("<rights>original license</rights>")
			if err = appendLicense(f, int64(len(data)), rights, "urn:test"); err != nil {
				t.Fatal(err)
			}
			info, err := f.Stat()
			if err != nil {
				t.Fatal(err)
			}
			next, pos, err := trailer(f, info.Size())
			if err != nil || pos <= int64(len(data)) || next["Prev"] != parser.Integer(prev) || next["ID"] == nil {
				t.Fatal(next, pos, err)
			}
			dict, err := encryptionDict(f, info.Size(), next["Encrypt"].(parser.IndirectRef))
			if err != nil || dict["EBX_BOOKID"] != parser.StringLiteral("urn:test") {
				t.Fatal(dict, err)
			}
			compressed, err := base64.StdEncoding.DecodeString(string(dict["ADEPT_LICENSE"].(parser.StringLiteral)))
			if err != nil {
				t.Fatal(err)
			}
			r := flate.NewReader(bytes.NewReader(compressed))
			defer r.Close()
			got, err := io.ReadAll(r)
			if err != nil || !bytes.Equal(got, rights) {
				t.Fatal(err, string(got))
			}
		})
	}
}

func samplePDF(stream bool) (string, int) {
	data := "%PDF-1.7\n4 2 obj\n<</Filter/EBX_HANDLER/V 4>>\nendobj\n"
	prev := len(data)
	tr := "/Size 7/Root 1 0 R/Encrypt 4 2 R/ID[<CAFE><BEEF>]"
	if stream {
		data += "6 0 obj\n<</Type/XRef" + tr + "/Length 0>>\nstream\n\nendstream\nendobj\n"
	} else {
		data += "xref\n4 1\n0000000009 00002 n\r\ntrailer\n<<" + tr + ">>\n"
	}
	data += fmt.Sprintf("startxref\n%d\n%%%%EOF\n", prev)
	return data, prev
}

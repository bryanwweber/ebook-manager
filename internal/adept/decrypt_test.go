package adept

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/benoitkugler/pdf/model"
	"github.com/benoitkugler/pdf/reader/file"
	"github.com/benoitkugler/pdf/reader/parser"
)

// Fixed vectors generated independently using PyCryptodome and raw DEFLATE.
const testKey = "0123456789abcdef"

func unhex(t *testing.T, s string) []byte {
	t.Helper()
	data, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func encryptedEPUB(t *testing.T, font bool) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	add := func(name string, data []byte) {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	entry := func(algo, path string) string {
		return fmt.Sprintf(`<e:EncryptedData><e:EncryptionMethod Algorithm="%s"/><e:CipherData><e:CipherReference URI="%s"/></e:CipherData></e:EncryptedData>`, algo, path)
	}
	manifest := `<encryption xmlns:e="` + xmlEnc + `">` + entry(xmlEnc+"aes128-cbc", "my%20chapter") + entry(uncompressed, "movie")
	if font {
		manifest += entry("http://www.idpf.org/2008/embedding", "font")
		add("font", []byte("unchanged"))
	}
	add(encryptionPath, []byte(manifest+"</encryption>"))
	add("mimetype", []byte("application/epub+zip"))
	add("my chapter", unhex(t, "0101010101010101010101010101010192da3c567822c4b328602c10ea74077c"))
	add("movie", unhex(t, "020202020202020202020202020202026e8b3ab47d3603f940b17425a69cfd49"))
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func encryptedPDF(t *testing.T, stream bool) []byte {
	t.Helper()
	title, page := "845cb30ebc7e22e784ca", "34a9b04f8fea7ec8ec34665718db4da2"
	if stream {
		title, page = "9c99910c91e3f211c077", "cad9b8ee86fff6443aedce13b7ee423b"
	}
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n")
	var offsets [9]int
	add := func(id, gen int, data string) {
		offsets[id] = buf.Len()
		fmt.Fprintf(&buf, "%d %d obj\n%s\nendobj\n", id, gen, data)
	}
	add(1, 0, "<</Type/Catalog/Pages 2 0 R/Names [<"+title+">]>>")
	add(2, 0, "<</Type/Pages/Count 1/Kids [5 0 R]>>")
	add(3, 2, "<</Length 16>>\nstream\n"+string(unhex(t, page))+"\nendstream")
	add(4, 0, "<</Filter/EBX_HANDLER/V 4/Length 128>>")
	add(5, 0, "<</Type/Page/Parent 2 0 R/MediaBox [0 0 100 100]/Contents 3 2 R>>")
	tr := "/Root 1 0 R/Encrypt 4 0 R/ID[<CAFE><BEEF>]"
	start := buf.Len()
	if stream {
		add(6, 0, "<</Type/ObjStm/N 1/First 4/Length 22>>\nstream\n"+string(unhex(t, "61401cda66650b95b43e6f141efd42cccb6b3a9479e5"))+"\nendstream")
		start = buf.Len()
		offsets[8] = start
		var rows []byte
		for i, pos := range offsets {
			kind, gen := byte(1), uint16(0)
			switch i {
			case 0:
				kind, gen = 0, 65535
			case 3:
				gen = 2
			case 7:
				kind, pos = 2, 6
			}
			rows = append(rows, kind)
			rows = binary.BigEndian.AppendUint32(rows, uint32(pos))
			rows = binary.BigEndian.AppendUint16(rows, gen)
		}
		var compressed bytes.Buffer
		zw := zlib.NewWriter(&compressed)
		if _, err := zw.Write(rows); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		add(8, 0, fmt.Sprintf("<</Type/XRef/Size 9%s/W[1 4 2]/Filter/FlateDecode/Length %d>>\nstream\n%s\nendstream", tr, compressed.Len(), compressed.Bytes()))
	} else {
		buf.WriteString("xref\n0 6\n0000000000 65535 f\r\n")
		for i := 1; i <= 5; i++ {
			gen := 0
			if i == 3 {
				gen = 2
			}
			fmt.Fprintf(&buf, "%010d %05d n\r\n", offsets[i], gen)
		}
		fmt.Fprintf(&buf, "trailer\n<</Size 6%s>>\n", tr)
	}
	fmt.Fprintf(&buf, "startxref\n%d\n%%%%EOF\n", start)
	return buf.Bytes()
}

func TestProcessedFulfillment(t *testing.T) {
	keys := generateIdentities(t)
	private, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"epub", "epub-font", "pdf", "pdf-stream", "missing-key", "wrong-key"} {
		t.Run(name, func(t *testing.T) {
			font, stream := name == "epub-font", name == "pdf-stream"
			payload := encryptedEPUB(t, font)
			session := []byte(testKey)
			if strings.HasPrefix(name, "pdf") {
				payload = encryptedPDF(t, stream)
				if stream {
					session = append([]byte{3}, session...)
				}
			}
			wrapped, err := rsa.EncryptPKCS1v15(rand.Reader, &private.PublicKey, session)
			if err != nil {
				t.Fatal(err)
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/Fulfill":
					fmt.Fprintf(w, `<response xmlns="%s"><fulfillmentResult><resourceItemInfo>
					<src>http://%s/book</src><licenseToken><licenseURL>urn:license</licenseURL><resource>urn:book</resource>
					<encryptedKey>%s</encryptedKey></licenseToken></resourceItemInfo></fulfillmentResult></response>`,
						ns, r.Host, base64.StdEncoding.EncodeToString(wrapped))
				case "/book":
					w.Write(payload)
				default:
					serveSample(t, w, r, false)
				}
			}))
			defer server.Close()
			dir := createActivation(t, keys, server.URL)
			if name != "missing-key" {
				a, err := loadActivation(dir)
				if err != nil {
					t.Fatal(err)
				}
				key := document("privateLicenseKey")
				raw := der
				if name == "wrong-key" {
					raw = x509.MarshalPKCS1PrivateKey(keys.adobe)
				}
				key.SetText(base64.StdEncoding.EncodeToString(raw))
				if err := a.remember("credentials", key); err != nil {
					t.Fatal(err)
				}
			}
			work := t.TempDir()
			ticket := []byte(`<fulfillmentToken xmlns="` + ns + `"><operatorURL>` + server.URL + `</operatorURL></fulfillmentToken>`)
			err = Fulfill(t.Context(), dir, ticket, work)
			if name == "missing-key" || name == "wrong-key" {
				if !errors.Is(err, ErrProcessing) {
					t.Fatal(err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			files, err := os.ReadDir(work)
			if err != nil || len(files) != 1 {
				t.Fatal(files, err)
			}
			path := filepath.Join(work, files[0].Name())
			if strings.HasPrefix(name, "pdf") {
				checkPDF(t, path, stream)
				return
			}
			z, err := zip.OpenReader(path)
			if err != nil {
				t.Fatal(err)
			}
			defer z.Close()
			if z.File[0].Name != "mimetype" || z.File[0].Method != zip.Store {
				t.Fatal("invalid mimetype")
			}
			if _, err := z.Open("META-INF/rights.xml"); !errors.Is(err, fs.ErrNotExist) {
				t.Fatal("rights retained")
			}
			for path, want := range map[string]string{"my chapter": "<p>Hello</p>", "movie": "video bytes"} {
				if data, err := fs.ReadFile(&z.Reader, path); err != nil || string(data) != want {
					t.Fatalf("%s: %q %v", path, data, err)
				}
			}
			manifest, err := fs.ReadFile(&z.Reader, encryptionPath)
			if font {
				data, readErr := fs.ReadFile(&z.Reader, "font")
				if err != nil || readErr != nil || string(data) != "unchanged" || !bytes.Contains(manifest, []byte("embedding")) || bytes.Contains(manifest, []byte("aes128")) {
					t.Fatal("incorrect mixed manifest")
				}
			} else if !errors.Is(err, fs.ErrNotExist) {
				t.Fatal("empty manifest retained")
			}
		})
	}
}

func checkPDF(t *testing.T, path string, stream bool) {
	t.Helper()
	doc, err := file.ReadFile(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Encrypt != nil || doc.XrefTable[4] != nil {
		t.Fatal("retained encryption dictionary")
	}
	title := doc.XrefTable[1].(parser.Dict)["Names"].(parser.Array)[0]
	if title != parser.HexLiteral("Test title") || string(doc.XrefTable[3].(model.ObjStream).Content) != "BT (Hello) Tj ET" {
		t.Fatal("wrong PDF content")
	}
	if stream && doc.XrefTable[7].(parser.Dict)["Test"] != parser.StringLiteral("inside") {
		t.Fatal("wrong object stream")
	}
}

func TestHardenedEnvelope(t *testing.T) {
	token := document("licenseToken")
	add(token, "resource", "urn:uuid:11111111-1111-1111-1111-111111111111")
	add(token, "device", "urn:uuid:aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	add(token, "fulfillment", "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa-0")
	data := unhex(t, "1d4020cacf6e38d6165e0799154373bb148274ddafac8693309be3894679d055")
	got, err := unwrapHardened(token, "19", 3, data)
	if err != nil || string(got) != testKey {
		t.Fatal("hardened envelope", err)
	}
}

func TestPlainBooks(t *testing.T) {
	// An unencrypted book needs no private license key.
	var b licensedBook
	var in, out bytes.Buffer
	z := zip.NewWriter(&in)
	w, err := z.Create("chapter")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = w.Write([]byte("plain text")); err != nil {
		t.Fatal(err)
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := b.decryptEPUB(t.Context(), bytes.NewReader(in.Bytes()), int64(in.Len()), &out); err != nil {
		t.Fatal(err)
	}
	got, err := zip.NewReader(bytes.NewReader(out.Bytes()), int64(out.Len()))
	if err != nil {
		t.Fatal(err)
	}
	if chapter, err := fs.ReadFile(got, "chapter"); err != nil || string(chapter) != "plain text" {
		t.Fatal(err, string(chapter))
	}

	out.Reset()
	data, _ := samplePDF(false)
	data = strings.Replace(data, "/Encrypt 4 2 R", "", 1)
	if err := b.decryptPDF(t.Context(), strings.NewReader(data), int64(len(data)), &out); err != nil || out.String() != data {
		t.Fatal("unprotected PDF changed", err)
	}
}

func TestMalformedEncryption(t *testing.T) {
	var b licensedBook
	for _, manifest := range []string{
		"<broken>",
		`<encryption xmlns="` + xmlEnc + `"><EncryptedData/></encryption>`,
		`<encryption xmlns="` + xmlEnc + `"><EncryptedData><EncryptionMethod Algorithm="` + xmlEnc + `aes128-cbc"/><CipherData><CipherReference URI="missing"/></CipherData></EncryptedData></encryption>`,
	} {
		var in, out bytes.Buffer
		z := zip.NewWriter(&in)
		w, err := z.Create(encryptionPath)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(manifest)); err != nil {
			t.Fatal(err)
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		if err := b.decryptEPUB(t.Context(), bytes.NewReader(in.Bytes()), int64(in.Len()), &out); err == nil {
			t.Error("accepted malformed encryption manifest", manifest)
		}
	}
}

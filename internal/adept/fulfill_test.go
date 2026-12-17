package adept

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"software.sslmate.com/src/go-pkcs12"
)

func TestWireHash(t *testing.T) {
	// Reference digest from ACSM Input 0.1.1.
	node, err := parse([]byte(`<fulfill xmlns="http://ns.adobe.com/adept" b="two" a="1"><name xml:lang="en"> foo<!--comment-->bar </name><hmac>secret</hmac></fulfill>`))
	if err != nil {
		t.Fatal(err)
	}
	h := sha1.New()
	hashNode(h, node)
	if got := fmt.Sprintf("%x", h.Sum(nil)); got != "709ec4bb3359df0207ec7a4fdb1a2158a4c64648" {
		t.Fatal(got)
	}
}

func createActivation(t *testing.T, key *rsa.PrivateKey, server string) string {
	t.Helper()
	dir := t.TempDir()
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	salt := []byte("0123456789abcdef")
	pfx, err := pkcs12.Legacy.Encode(key, cert, nil, base64.StdEncoding.EncodeToString(salt))
	if err != nil {
		t.Fatal(err)
	}
	credentials := `<pkcs12 ofByteBooks="%s">%s</pkcs12><licenseCertificate ofByteBooks="%[1]s">license</licenseCertificate><authenticationCertificate ofByteBooks="%[1]s">auth</authenticationCertificate>`
	account := `<activationInfo xmlns="` + ns + `"><credentials><user>user</user>`
	for _, vendor := range []string{"true", "false"} {
		account += fmt.Sprintf(credentials, vendor, base64.StdEncoding.EncodeToString(pfx))
	}
	account += `</credentials><activationToken><device>device</device><activationURL>` + server + `</activationURL></activationToken></activationInfo>`
	device := `<deviceInfo xmlns="` + ns + `"><fingerprint>abc</fingerprint><deviceType>standalone</deviceType><version name="hobbes" value="1"/></deviceInfo>`
	for name, data := range map[string]string{"activation.xml": account, "devicesalt": string(salt), "device.xml": device} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestFulfill(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	var auth, licenses, books atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
				return
			}
			root, err := parse(body)
			if err != nil {
				t.Error(err)
				return
			}
			if r.URL.Path != "/Auth" {
				h := sha1.New()
				hashNode(h, root)
				sig, err := base64.StdEncoding.DecodeString(value(root, "signature"))
				if err != nil || rsa.VerifyPKCS1v15(&key.PublicKey, 0, h.Sum(nil), sig) != nil {
					t.Error("invalid signature")
				}
			}
			if r.URL.Path == "/Fulfill" && (value(root, "targetDevice", "fingerprint") != "abc" || value(root, "fulfillmentToken", "operatorURL") == "") {
				t.Error("missing device or ticket")
			}
		}
		switch r.URL.Path {
		case "/Auth":
			auth.Add(1)
			io.WriteString(w, `<success xmlns="`+ns+`"/>`)
		case "/InitLicenseService":
			io.WriteString(w, `<success xmlns="`+ns+`"/>`)
		case "/Fulfill":
			if r.URL.Query().Get("ofByteBooks") == "1" {
				io.WriteString(w, `<error xmlns="`+ns+`" data="E_ADEPT_INVALID_CERTIFICATE"/>`)
				return
			}
			books.Add(1)
			fmt.Fprintf(w, `<response xmlns="%s" xmlns:dc="http://purl.org/dc/elements/1.1/"><fulfillmentResult><resourceItemInfo>
			<src>http://%s/book</src><metadata><dc:title>../Title?</dc:title></metadata>
			<licenseToken><licenseURL>urn:license</licenseURL><resource>urn:book</resource><signature>original</signature></licenseToken>
			</resourceItemInfo></fulfillmentResult></response>`, ns, r.Host)
		case "/LicenseServiceInfo":
			licenses.Add(1)
			if r.URL.Query().Get("licenseURL") != "urn:license" {
				t.Error("wrong license query")
			}
			io.WriteString(w, `<licenseServiceInfo xmlns="`+ns+`"><licenseURL>urn:license</licenseURL><certificate>cert</certificate></licenseServiceInfo>`)
		case "/book":
			z := zip.NewWriter(w)
			f, err := z.Create("payload")
			if err != nil {
				t.Error(err)
				return
			}
			io.WriteString(f, "encrypted bytes")
			if err = z.Close(); err != nil {
				t.Error(err)
			}
		default:
			t.Errorf("unhandled request %s", r.URL.Path)
		}
	}))
	defer server.Close()
	dir := createActivation(t, key, server.URL)
	for range 2 {
		work := t.TempDir()
		ticket := []byte(`<fulfillmentToken xmlns="` + ns + `"><operatorURL>` + server.URL + `</operatorURL></fulfillmentToken>`)
		if err = Fulfill(t.Context(), dir, ticket, work); err != nil {
			t.Fatal(err)
		}
		book, err := zip.OpenReader(filepath.Join(work, "_Title_.epub"))
		if err != nil {
			t.Fatal(err)
		}
		defer book.Close()
		if len(book.File) != 2 || book.File[1].Name != "META-INF/rights.xml" {
			t.Fatal(book.File)
		}
		for i, f := range book.File {
			stream, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(stream)
			stream.Close()
			if err != nil {
				t.Fatal(err)
			}
			if i == 0 {
				if string(data) != "encrypted bytes" {
					t.Fatal("payload changed")
				}
				continue
			}
			root, err := parse(data)
			if err != nil || value(root, "licenseToken", "signature") != "original" || value(root, "licenseServiceInfo", "certificate") != "cert" {
				t.Fatalf("bad rights %s: %v", data, err)
			}
		}
	}
	if auth.Load() != 1 || licenses.Load() != 1 || books.Load() != 2 {
		t.Fatal("activation cache not reused")
	}
}

func TestInvalidInput(t *testing.T) {
	for _, input := range []string{"", "<test/>", `<ticket xmlns="` + ns + `">&secret;</ticket>`} {
		if _, err := parse([]byte(input)); err == nil {
			t.Fatalf("accepted %q", input)
		}
	}
	for _, title := range []string{"../", "CON", strings.Repeat("☃", 100), "..\\book", "...", "a\x00b"} {
		if name := filename(title); len(name) > 200 || name == "" || name == "CON" || strings.ContainsAny(name, "/\\\x00") || strings.HasPrefix(name, ".") {
			t.Fatal(name)
		}
	}
	if writeEPUB(bytes.NewReader(nil), 0, filepath.Join(t.TempDir(), "invalid.epub"), nil) == nil {
		t.Fatal("accepted malformed archive")
	}
}

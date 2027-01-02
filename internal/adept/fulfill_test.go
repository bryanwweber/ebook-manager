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

	"github.com/bryanwweber/ebook-manager/internal/library"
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

type testIdentities struct {
	byteBooks, adobe *rsa.PrivateKey
	issuedAt         time.Time
}

func generateIdentities(t *testing.T) testIdentities {
	t.Helper()
	generate := func() *rsa.PrivateKey {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	return testIdentities{byteBooks: generate(), adobe: generate(), issuedAt: time.Now()}
}

func openLibrary(t *testing.T, dir string) *library.DB {
	t.Helper()
	db, err := library.Open(filepath.Join(dir, "library.db"), filepath.Join(dir, "covers"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

type activationOptions struct {
	privateKey     []byte
	cachedOperator bool
}

func createActivation(t *testing.T, keys testIdentities, server string, opts activationOptions) string {
	t.Helper()
	dir := t.TempDir()
	salt := []byte("0123456789abcdef")
	credentials := func(key *rsa.PrivateKey, vendor string) string {
		// The reference and Go activations must send identical certificates
		// to /Auth even when created on opposite sides of a second boundary.
		template := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: keys.issuedAt, NotAfter: keys.issuedAt.Add(time.Hour)}
		der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
		if err != nil {
			t.Fatal(err)
		}
		cert, err := x509.ParseCertificate(der)
		if err != nil {
			t.Fatal(err)
		}
		pfx, err := pkcs12.Legacy.Encode(key, cert, nil, base64.StdEncoding.EncodeToString(salt))
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf(`<pkcs12 ofByteBooks="%s">%s</pkcs12><licenseCertificate ofByteBooks="%[1]s">license-%[1]s</licenseCertificate><authenticationCertificate ofByteBooks="%[1]s">auth-%[1]s</authenticationCertificate>`, vendor, base64.StdEncoding.EncodeToString(pfx))
	}
	account := `<activationInfo xmlns="` + ns + `"><credentials><user>user</user>`
	account += credentials(keys.byteBooks, "true") + credentials(keys.adobe, "false")
	if opts.privateKey != nil {
		account += `<privateLicenseKey>` + base64.StdEncoding.EncodeToString(opts.privateKey) + `</privateLicenseKey>`
	}
	account += `</credentials><activationToken><device>device</device><activationURL>` + server + `</activationURL></activationToken>`
	if opts.cachedOperator {
		account += `<operatorURLList><user>user</user><operatorURL>` + server + `/Fulfill</operatorURL></operatorURLList>`
	}
	account += `</activationInfo>`
	device := `<deviceInfo xmlns="` + ns + `"><fingerprint>abc</fingerprint><deviceType>standalone</deviceType><version name="hobbes" value="1"/><version name="clientOS" value="Linux"/><version name="clientLocale" value="en"/></deviceInfo>`
	for name, data := range map[string]string{"activation.xml": account, "devicesalt": string(salt), "device.xml": device} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestPreEncodedDeviceSalt(t *testing.T) {
	dir := createActivation(t, generateIdentities(t), "", activationOptions{})
	password := base64.StdEncoding.EncodeToString([]byte("0123456789abcdef"))
	if err := os.WriteFile(filepath.Join(dir, "devicesalt.b64"), []byte(password+"\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "devicesalt"), []byte("stale"), 0600); err != nil {
		t.Fatal(err)
	}
	a, err := loadActivation(openLibrary(t, t.TempDir()), dir)
	if err != nil {
		t.Fatal(err)
	}
	if a.password != password {
		t.Fatal("expected the password from devicesalt.b64")
	}
}

func TestFulfill(t *testing.T) {
	keys := generateIdentities(t)
	var auth, initService, licenses, books atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestSummary(t, r, keys)
		switch r.URL.Path {
		case "/Auth":
			auth.Add(1)
		case "/InitLicenseService":
			initService.Add(1)
		case "/Fulfill":
			if books.Load() > 0 && r.URL.Query().Get("ofByteBooks") == "1" {
				io.WriteString(w, `<error xmlns="`+ns+`" data="E_ADEPT_INVALID_CERTIFICATE"/>`)
				return
			}
			books.Add(1)
		case "/LicenseServiceInfo":
			licenses.Add(1)
			if r.URL.Query().Get("licenseURL") != "urn:license" {
				t.Error("wrong license query")
			}
		}
		serveSample(t, w, r, false)
	}))
	defer server.Close()
	dir := createActivation(t, keys, server.URL, activationOptions{})
	path := filepath.Join(dir, "activation.xml")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0400); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0700)
	catalog := t.TempDir()
	for range 2 {
		db := openLibrary(t, catalog)
		work := t.TempDir()
		ticket := []byte(`<fulfillmentToken xmlns="` + ns + `"><operatorURL>` + server.URL + `</operatorURL></fulfillmentToken>` + "\r\n")
		if _, err := downloadLicensedBook(t.Context(), db, dir, ticket, work); err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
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
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
		t.Fatalf("activation.xml changed or unreadable: %v", err)
	}
	if auth.Load() != 1 || initService.Load() != 1 || licenses.Load() != 1 || books.Load() != 2 {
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

func TestWireFieldLength(t *testing.T) {
	root := document("fulfill")
	node := add(root, "child", strings.Repeat("x", 65536))
	node.CreateAttr("value", strings.Repeat("x", 65535))
	if err := hashNode(sha1.New(), root); err != nil {
		t.Fatal(err)
	}
	node.CreateAttr("value", strings.Repeat("é", 32768))
	if err := hashNode(sha1.New(), root); err == nil {
		t.Fatal("accepted an attribute longer than its two-byte length field")
	}
}

func TestExpandedResourceBudget(t *testing.T) {
	remaining := int64(5)
	for _, data := range []string{"abc", "de"} {
		if _, err := copyExpanded(io.Discard, strings.NewReader(data), &remaining); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := copyExpanded(io.Discard, strings.NewReader("more"), &remaining); err != ErrProcessing || n != 1 {
		t.Fatalf("over budget: copied %d, error %v", n, err)
	}
}

package adept

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"context"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/benoitkugler/pdf/reader/parser"
)

// Run the two public calls used by the original service. The standalone CLI
// exits zero on some failures, so use a distinct status for a rejected ticket.
const referenceDriver = `
import sys
sys.path.insert(0, sys.argv[1])
import fulfill
from acsm_input import libadobe
libadobe.update_account_path(sys.argv[2])
ok, reply = fulfill.fulfill(sys.argv[3])
if not ok or not fulfill.download(reply):
    sys.exit(42)
`

func referencePlugin(t *testing.T) string {
	t.Helper()
	archive := os.Getenv("ACSM_INPUT_ZIP")
	if archive == "" {
		t.Skip("set ACSM_INPUT_ZIP to compare with ACSM Input v0.1.1")
	}
	data, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprintf("%x", sha256.Sum256(data)) != "69c1beb8f6072e9dac1dc191b9177ce7c664705b71a5e009a8f1c14cf19b6283" {
		t.Fatal("ACSM Input v0.1.1 checksum mismatch")
	}
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.CopyFS(dir, reader); err != nil {
		t.Fatal(err)
	}
	return dir
}

func runReference(t *testing.T, plugin, dir, work string, ticket []byte) bool {
	t.Helper()
	path := filepath.Join(t.TempDir(), "request.acsm")
	if err := os.WriteFile(path, ticket, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", "-I", "-B", "-c", referenceDriver, plugin, dir, path)
	cmd.Dir = work
	cmd.Env = append(os.Environ(), "no_proxy=127.0.0.1", "NO_PROXY=127.0.0.1")
	// The plugin prints license data on stdout. Only show unexpected errors.
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 42 {
		return false
	}
	if err != nil {
		t.Fatalf("reference plugin: %v: %s", err, stderr.String())
	}
	return true
}

func TestPluginParity(t *testing.T) {
	plugin := referencePlugin(t)
	keys := generateIdentities(t)
	for _, tc := range []struct {
		name        string
		cached      bool
		reject      string
		wantSuccess bool
	}{
		{"epub", false, "", true},
		{"pdf", false, "", true},
		{"auth fallback", false, "/Auth", true},
		{"cached fallback", true, "/Fulfill", true},
		{"fresh rejection", false, "/Fulfill", false},
		{"init rejection", false, "/InitLicenseService", false},
		{"reauthorize", true, "/Auth", true},
		{"unavailable", true, "", false},
		{"rejected ticket", true, "", false},
		{"entity", false, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var trace []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				trace = append(trace, requestSummary(t, r, keys))
				if r.URL.Path == tc.reject && r.URL.Query().Get("ofByteBooks") == "1" {
					fmt.Fprintf(w, `<error xmlns="%s" data="E_ADEPT_INVALID_CERTIFICATE"/>`, ns)
					return
				}
				if r.URL.Path == "/Fulfill" {
					if tc.name == "reauthorize" && len(trace) == 1 {
						fmt.Fprintf(w, `<error xmlns="%s" data="E_ADEPT_DISTRIBUTOR_AUTH"/>`, ns)
						return
					}
					if tc.name == "unavailable" {
						http.Error(w, "unavailable", http.StatusServiceUnavailable)
						return
					}
					if tc.name == "rejected ticket" {
						fmt.Fprintf(w, `<error xmlns="%s" data="E_ADEPT_REQUEST_EXPIRED"/>`, ns)
						return
					}
				}
				serveSample(t, w, r, tc.name == "pdf")
			}))
			defer server.Close()
			// Seed the same authorization in the plugin's XML and our SQLite cache.
			dir := createActivation(t, keys, server.URL, activationOptions{cachedOperator: tc.cached})
			goDir := createActivation(t, keys, server.URL, activationOptions{})
			db := openLibrary(t, t.TempDir())
			if tc.cached {
				if err := db.ADEPTCache("user", "device").RememberOperator(t.Context(), server.URL+"/Fulfill"); err != nil {
					t.Fatal(err)
				}
			}
			ticket := `<!DOCTYPE fulfillmentToken><fulfillmentToken xmlns="` + ns + `" auth="user"><operatorURL>` + server.URL + `</operatorURL><transaction>test</transaction></fulfillmentToken>`
			if tc.name == "entity" {
				ticket = strings.Replace(ticket, "<!DOCTYPE fulfillmentToken>", `<!DOCTYPE fulfillmentToken [<!ENTITY x "test">]>`, 1)
				ticket = strings.Replace(ticket, ">test<", ">&x;<", 1)
			}
			refWork, goWork := t.TempDir(), t.TempDir()
			want := runReference(t, plugin, dir, refWork, []byte(ticket))
			mu.Lock()
			expected := trace
			trace = nil
			mu.Unlock()
			_, err := downloadLicensedBook(t.Context(), db, goDir, []byte(ticket), goWork)
			mu.Lock()
			defer mu.Unlock()
			if want != tc.wantSuccess || (err == nil) != want || !slices.Equal(expected, trace) {
				t.Fatalf("plugin success=%v requests=%v\nGo error=%v requests=%v", want, expected, err, trace)
			}
			if want && bookSummary(t, goWork) != bookSummary(t, refWork) {
				t.Error("book filename, payload or rights differ")
			}
		})
	}
}

func requestSummary(t *testing.T, r *http.Request, keys testIdentities) string {
	summary := r.Method + " " + r.URL.Path + "?" + r.URL.Query().Encode()
	if r.Method != "POST" {
		return summary
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		t.Error(err)
		return summary
	}
	root, err := parse(body)
	if err != nil {
		t.Error(err)
		return summary
	}
	h := sha1.New()
	hashNode(h, root)
	if r.URL.Path == "/Fulfill" && (value(root, "targetDevice", "fingerprint") != "abc" || value(root, "fulfillmentToken", "operatorURL") == "") {
		t.Error("missing device or ticket")
	}
	if r.URL.Path != "/Auth" {
		key := keys.adobe
		if r.URL.Query().Get("ofByteBooks") == "1" {
			key = keys.byteBooks
		}
		sig, err := base64.StdEncoding.DecodeString(value(root, "signature"))
		if err != nil || rsa.VerifyPKCS1v15(&key.PublicKey, 0, h.Sum(nil), sig) != nil {
			t.Error("invalid request signature")
		}
	}
	// These are the only time-dependent fields. Verify the signature before
	// normalizing them, then compare the digest of the complete signed XML.
	if r.URL.Path == "/InitLicenseService" {
		for _, tag := range []string{"expiration", "nonce"} {
			if value(root, tag) == "" {
				t.Errorf("missing %s", tag)
				return summary
			}
			child(root, tag).SetText("normalized")
		}
		h.Reset()
		hashNode(h, root)
	}
	return fmt.Sprintf("%s %s %x", summary, r.Header.Get("Content-Type"), h.Sum(nil))
}

func bookSummary(t *testing.T, dir string) string {
	t.Helper()
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatalf("expected one book: %v %v", files, err)
	}
	name := files[0].Name()
	path := filepath.Join(dir, name)
	var rights io.ReadCloser
	switch filepath.Ext(name) {
	case ".epub":
		z, err := zip.OpenReader(path)
		if err != nil {
			t.Fatal(err)
		}
		defer z.Close()
		payload, err := z.Open("payload")
		if err != nil {
			t.Fatal(err)
		}
		defer payload.Close()
		if data, err := io.ReadAll(payload); err != nil || string(data) != "encrypted bytes" {
			t.Fatal("payload changed")
		}
		rights, err = z.Open("META-INF/rights.xml")
		if err != nil {
			t.Fatal(err)
		}
	case ".pdf":
		data, err := os.ReadFile(path)
		original, _ := samplePDF(false)
		if err != nil || !bytes.HasPrefix(data, []byte(original)) {
			t.Fatal("PDF payload changed")
		}
		dict, err := encryptionDict(bytes.NewReader(data), int64(len(data)), parser.IndirectRef{ObjectNumber: 4, GenerationNumber: 2})
		if err != nil || dict["EBX_BOOKID"] != parser.StringLiteral("urn:book") {
			t.Fatal("missing PDF license", err)
		}
		encoded := dict["ADEPT_LICENSE"].(parser.StringLiteral)
		rights = flate.NewReader(base64.NewDecoder(base64.StdEncoding, strings.NewReader(string(encoded))))
	default:
		t.Fatalf("unexpected book %s", name)
	}
	defer rights.Close()
	data, err := io.ReadAll(rights)
	if err != nil {
		t.Fatal(err)
	}
	root, err := parse(data)
	if err != nil {
		t.Fatal(err)
	}
	h := sha1.New()
	hashNode(h, root)
	return fmt.Sprintf("%s %x %s", name, h.Sum(nil), value(root, "licenseToken", "signature"))
}

func serveSample(t *testing.T, w http.ResponseWriter, r *http.Request, pdf bool) {
	switch r.URL.Path {
	case "/Auth", "/InitLicenseService":
		fmt.Fprintf(w, `<success xmlns="%s"/>`, ns)
	case "/Fulfill":
		fmt.Fprintf(w, `<response xmlns="%s" xmlns:dc="http://purl.org/dc/elements/1.1/"><fulfillmentResult><resourceItemInfo>
						<src>http://%s/book</src><metadata><dc:title>../Title?</dc:title></metadata>
						<licenseToken><licenseURL>urn:license</licenseURL><resource>urn:book</resource><signature>original</signature></licenseToken>
						</resourceItemInfo></fulfillmentResult></response>`, ns, r.Host)
	case "/LicenseServiceInfo":
		fmt.Fprintf(w, `<licenseServiceInfo xmlns="%s"><licenseURL>urn:license</licenseURL><certificate>cert</certificate></licenseServiceInfo>`, ns)
	case "/book":
		if pdf {
			data, _ := samplePDF(false)
			io.WriteString(w, data)
			return
		}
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
		t.Errorf("unexpected endpoint %s", r.URL.Path)
	}
}

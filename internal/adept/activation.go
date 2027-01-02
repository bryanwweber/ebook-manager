package adept

import (
	"crypto/rsa"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/beevik/etree"
	"github.com/bryanwweber/ebook-manager/internal/library"
	"software.sslmate.com/src/go-pkcs12"
)

type activation struct {
	cache                                   library.ADEPTCache
	xml, device                             *etree.Element
	user, deviceID, fingerprint, deviceType string
	password                                string
}

// DeviceSaltPath prefers a pre-encoded password when both files exist.
func DeviceSaltPath(dir string) string {
	path := filepath.Join(dir, "devicesalt.b64")
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return filepath.Join(dir, "devicesalt")
	}
	return path
}

func loadActivation(db *library.DB, dir string) (*activation, error) {
	read := func(name string) (*etree.Element, error) {
		raw, err := os.ReadFile(filepath.Join(dir, name)) // #nosec G304 -- Fixed XML filenames under the operator-configured activation directory.
		if err != nil {
			return nil, err
		}
		return parse(raw)
	}
	account, err := read("activation.xml")
	if err != nil {
		return nil, err
	}
	device, err := read("device.xml")
	if err != nil {
		return nil, err
	}
	saltPath := DeviceSaltPath(dir)
	salt, err := os.ReadFile(saltPath) // #nosec G304 -- DeviceSaltPath selects one of two fixed activation filenames.
	if err != nil {
		return nil, err
	}
	var password string
	if filepath.Ext(saltPath) == ".b64" {
		password = strings.TrimRight(string(salt), "\r\n")
	} else {
		password = base64.StdEncoding.EncodeToString(salt)
	}
	token := child(account, "activationToken")
	a := &activation{
		xml: account, device: device,
		user: value(account, "credentials", "user"), deviceID: value(token, "device"),
		fingerprint: value(token, "fingerprint"), deviceType: value(token, "deviceType"),
		password: password,
	}
	if a.fingerprint == "" || a.deviceType == "" {
		a.fingerprint, a.deviceType = value(device, "fingerprint"), value(device, "deviceType")
	}
	if a.user == "" || a.deviceID == "" || a.deviceType == "" || a.fingerprint == "" {
		return nil, errors.New("incomplete activation")
	}
	a.cache = db.ADEPTCache(a.user, a.deviceID)
	return a, nil
}

type identity struct {
	byteBooks           bool
	key                 *rsa.PrivateKey
	cert, license, auth string
}

func (a *activation) identity(byteBooks bool) (*identity, error) {
	credentials := child(a.xml, "credentials")
	field := func(name string) string {
		for e := range credentials.SelectElementsSeq(name) {
			if e.NamespaceURI() == ns && (e.SelectAttrValue("ofByteBooks", "false") == "true") == byteBooks {
				return strings.TrimSpace(e.Text())
			}
		}
		return ""
	}
	id := &identity{byteBooks: byteBooks, license: field("licenseCertificate"), auth: field("authenticationCertificate")}
	pfx := field("pkcs12")
	if pfx == "" || id.license == "" || id.auth == "" {
		return nil, errors.New("missing credentials")
	}
	raw, err := base64.StdEncoding.DecodeString(pfx)
	if err != nil {
		return nil, err
	}
	key, cert, _, err := pkcs12.DecodeChain(raw, a.password)
	if err != nil {
		return nil, err
	}
	var ok bool
	if id.key, ok = key.(*rsa.PrivateKey); !ok || cert == nil {
		return nil, errors.New("invalid signing credentials")
	}
	id.cert = base64.StdEncoding.EncodeToString(cert.Raw)
	return id, nil
}

func (a *activation) request(ticket *etree.Element) *etree.Element {
	request := document("fulfill")
	add(request, "user", a.user)
	add(request, "device", a.deviceID)
	add(request, "deviceType", a.deviceType)
	request.AddChild(ticket.Copy())
	target := add(request, "targetDevice", "")
	versions := map[string]string{}
	for version := range a.device.SelectElementsSeq("version") {
		versions[version.SelectAttrValue("name", "")] = version.SelectAttrValue("value", "")
	}
	add(target, "softwareVersion", versions["hobbes"])
	add(target, "clientOS", versions["clientOS"])
	add(target, "clientLocale", versions["clientLocale"])
	add(target, "clientVersion", "com.dtsbytebooks.digitaleditions.exe v5.0.76")
	add(target, "deviceType", a.deviceType)
	// The spelling is part of the ByteBooks client identifier.
	add(target, "productName", "ByteBooks Digitial Editions")
	add(target, "fingerprint", a.fingerprint)
	token := add(target, "activationToken", "")
	add(token, "user", a.user)
	add(token, "device", a.deviceID)
	return request
}

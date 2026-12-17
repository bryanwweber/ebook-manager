package adept

import (
	"crypto/rsa"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/beevik/etree"
	"software.sslmate.com/src/go-pkcs12"
)

type activation struct {
	path                                    string
	xml, device                             *etree.Element
	user, deviceID, fingerprint, deviceType string
	password                                string
}

func loadActivation(dir string) (*activation, error) {
	read := func(name string) (*etree.Element, error) {
		raw, err := os.ReadFile(filepath.Join(dir, name))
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
	salt, err := os.ReadFile(filepath.Join(dir, "devicesalt"))
	if err != nil {
		return nil, err
	}
	token := child(account, "activationToken")
	a := &activation{
		path: filepath.Join(dir, "activation.xml"), xml: account, device: device,
		user: value(account, "credentials", "user"), deviceID: value(token, "device"),
		fingerprint: value(token, "fingerprint"), deviceType: value(token, "deviceType"),
		password: base64.StdEncoding.EncodeToString(salt),
	}
	if a.fingerprint == "" || a.deviceType == "" {
		a.fingerprint, a.deviceType = value(device, "fingerprint"), value(device, "deviceType")
	}
	if a.user == "" || a.deviceID == "" || a.deviceType == "" || a.fingerprint == "" {
		return nil, errors.New("incomplete activation")
	}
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

// Add to the existing activation only after the distributor accepts a request.
// The temporary file is private and is replaced atomically on the same mount.
func (a *activation) remember(list string, item *etree.Element) error {
	parent := child(a.xml, list)
	if parent == nil {
		parent = document(list)
		a.xml.AddChild(parent)
		if list == "operatorURLList" {
			add(parent, "user", a.user)
		}
	}
	parent.AddChild(item)
	data, err := encode(a.xml)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(a.path), ".activation-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), a.path)
}

func (a *activation) authorized(endpoint string) bool {
	if list := child(a.xml, "operatorURLList"); list != nil {
		for e := range list.SelectElementsSeq("operatorURL") {
			if strings.TrimSpace(e.Text()) == endpoint {
				return true
			}
		}
	}
	return false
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

package adept

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/beevik/etree"
)

// Fulfill processes one ticket in the inbox worker's private staging directory.
// Only the completed book is eligible for publication.
func Fulfill(ctx context.Context, dir string, data []byte, work string) error {
	book, err := downloadLicensedBook(ctx, dir, data, work)
	if err != nil {
		return err
	}
	if err := book.process(ctx); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrProcessing
	}
	return ctx.Err()
}

type licensedBook struct {
	path       string
	activation *activation
	token      *etree.Element
}

// downloadLicensedBook performs the same licensed download as ACSM Input.
func downloadLicensedBook(ctx context.Context, dir string, data []byte, work string) (*licensedBook, error) {
	ticket, err := parse(data)
	if err != nil {
		return nil, err
	}
	operator := strings.TrimRight(value(ticket, "operatorURL"), "/")
	if ticket.Tag != "fulfillmentToken" || operator == "" {
		return nil, errors.New("invalid ticket")
	}
	if !strings.Contains(operator, "://") {
		operator = "http://" + operator
	}
	a, err := loadActivation(dir)
	if err != nil {
		return nil, err
	}
	item, id, err := a.redeem(ctx, operator, ticket)
	if err != nil {
		return nil, err
	}
	token := child(item, "licenseToken")
	licenseURL := value(token, "licenseURL")
	src := value(item, "src")
	if licenseURL == "" || src == "" {
		return nil, errors.New("invalid fulfillment response")
	}
	cert, err := a.certificate(ctx, id, operator, licenseURL)
	if err != nil {
		return nil, err
	}
	rights := document("rights")
	rights.AddChild(standalone(token))
	service := add(rights, "licenseServiceInfo", "")
	add(service, "licenseURL", licenseURL)
	add(service, "certificate", cert)
	license, err := encode(rights)
	if err != nil {
		return nil, err
	}
	title := ""
	if metadata := child(item, "metadata"); metadata != nil {
		for field := range metadata.SelectElementsSeq("title") {
			if field.NamespaceURI() == "http://purl.org/dc/elements/1.1/" {
				title = field.Text()
				break
			}
		}
	}
	path, err := download(ctx, work, src, title, license, value(token, "resource"))
	if err != nil {
		return nil, err
	}
	return &licensedBook{path: path, activation: a, token: token}, nil
}

func send(ctx context.Context, endpoint string, body []byte) (io.ReadCloser, error) {
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "book2png")
	req.Header.Set("Accept", "*/*")
	if body != nil {
		req.Header.Set("Content-Type", "application/vnd.adobe.adept+xml")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, errors.New("distributor HTTP error")
	}
	return resp.Body, nil
}

var (
	errCertificate = errors.New("certificate rejected")
	errAuth        = errors.New("operator authentication required")
)

func (id *identity) exchange(ctx context.Context, endpoint string, request *etree.Element) (*etree.Element, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if id.byteBooks {
		if strings.Contains(endpoint, "?") {
			endpoint += "&ofByteBooks=1"
		} else {
			endpoint += "?ofByteBooks=1"
		}
	}
	var body []byte
	if request != nil {
		if request.Tag != "credentials" {
			if err := sign(id.key, request); err != nil {
				return nil, err
			}
		}
		var err error
		body, err = encode(request)
		if err != nil {
			return nil, err
		}
	}
	stream, err := send(ctx, endpoint, body)
	if err != nil {
		return nil, err
	}
	defer stream.Close()
	raw, err := io.ReadAll(io.LimitReader(stream, 8<<20))
	if err != nil {
		return nil, err
	}
	reply, err := parse(raw)
	if err != nil {
		return nil, err
	}
	if reply.Tag == "error" {
		code := reply.SelectAttrValue("data", "")
		switch {
		case strings.Contains(code, "E_ADEPT_INVALID_CERTIFICATE"):
			return nil, errCertificate
		case strings.Contains(code, "E_ADEPT_DISTRIBUTOR_AUTH"):
			return nil, errAuth
		default:
			return nil, errors.New("distributor rejected request")
		}
	}
	return reply, nil
}

func (a *activation) authenticate(ctx context.Context, id *identity, operator string) error {
	auth := document("credentials")
	add(auth, "user", a.user)
	add(auth, "certificate", id.cert)
	add(auth, "licenseCertificate", id.license)
	add(auth, "authenticationCertificate", id.auth)
	reply, err := id.exchange(ctx, operator+"/Auth", auth)
	if err != nil {
		return err
	}
	if reply.Tag != "success" {
		return errors.New("operator rejected credentials")
	}

	return nil
}

func (a *activation) initLicenseService(ctx context.Context, id *identity, operator string) error {
	request := document("licenseServiceRequest")
	request.CreateAttr("identity", "user")
	add(request, "operatorURL", operator)
	now := time.Now().UTC()
	var nonce [12]byte
	// Milliseconds since year zero, followed by a four-byte counter.
	binary.LittleEndian.PutUint64(nonce[:], uint64(now.UnixMilli()+62167219200000))
	add(request, "nonce", base64.StdEncoding.EncodeToString(nonce[:]))
	add(request, "expiration", now.Add(10*time.Minute).Format(time.RFC3339))
	add(request, "user", a.user)
	endpoint := strings.TrimSuffix(value(a.xml, "activationToken", "activationURL"), "/") + "/InitLicenseService"
	reply, err := id.exchange(ctx, endpoint, request)
	if err != nil {
		return err
	}
	if reply.Tag != "success" {
		return errors.New("license service initialization failed")
	}
	if a.authorized(operator + "/Fulfill") {
		return nil
	}
	entry := document("operatorURL")
	entry.SetText(operator + "/Fulfill")
	return a.remember("operatorURLList", entry)
}

// Only the operator's /Auth response can select a different identity during
// authorization. An initialization failure must stop before submitting a ticket.
func (a *activation) operatorIdentity(ctx context.Context, operator string, cached bool) (*identity, error) {
	for _, byteBooks := range []bool{true, false} {
		id, err := a.identity(byteBooks)
		if err != nil {
			continue
		}
		if cached {
			return id, nil
		}
		err = a.authenticate(ctx, id, operator)
		if errors.Is(err, errCertificate) {
			continue
		}
		if err != nil {
			return nil, err
		}
		return id, a.initLicenseService(ctx, id, operator)
	}
	return nil, errCertificate
}

func (a *activation) redeem(ctx context.Context, operator string, ticket *etree.Element) (*etree.Element, *identity, error) {
	endpoint := operator + "/Fulfill"
	cached := a.authorized(endpoint)
	id, err := a.operatorIdentity(ctx, operator, cached)
	if err != nil {
		return nil, nil, err
	}
	reply, err := id.exchange(ctx, endpoint, a.request(ticket))
	// Only a cached authorization leaves the previously accepted vendor
	// unknown. Never retry after an ambiguous failure such as a timeout.
	if cached && id.byteBooks && errors.Is(err, errCertificate) {
		if adobe, identityErr := a.identity(false); identityErr == nil {
			id = adobe
			reply, err = id.exchange(ctx, endpoint, a.request(ticket))
		}
	}
	if errors.Is(err, errAuth) {
		id, err = a.operatorIdentity(ctx, operator, false)
		if err == nil {
			reply, err = id.exchange(ctx, endpoint, a.request(ticket))
		}
	}
	if err != nil {
		return nil, nil, err
	}
	return child(reply, "fulfillmentResult", "resourceItemInfo"), id, nil
}

func (a *activation) certificate(ctx context.Context, id *identity, operator, licenseURL string) (string, error) {
	if list := child(a.xml, "licenseServices"); list != nil {
		for entry := range list.SelectElementsSeq("licenseServiceInfo") {
			if value(entry, "licenseURL") == licenseURL && value(entry, "certificate") != "" {
				return value(entry, "certificate"), nil
			}
		}
	}
	reply, err := id.exchange(ctx, operator+"/LicenseServiceInfo?licenseURL="+url.QueryEscape(licenseURL), nil)
	if err != nil {
		return "", err
	}
	cert := value(reply, "certificate")
	if reply.Tag != "licenseServiceInfo" || value(reply, "licenseURL") != licenseURL || cert == "" {
		return "", errors.New("invalid license service certificate response")
	}
	entry := document("licenseServiceInfo")
	add(entry, "licenseURL", licenseURL)
	add(entry, "certificate", cert)
	return cert, a.remember("licenseServices", entry)
}

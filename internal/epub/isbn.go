package epub

import (
	"errors"
	"strings"

	"github.com/beevik/etree"
)

// NormalizeISBN accepts ISBN-10 (including a final X) and ISBN-13.
func NormalizeISBN(value string) (string, bool) {
	s := strings.NewReplacer(" ", "", "-", "", "x", "X").Replace(strings.TrimSpace(value))
	if len(s) != 10 && (len(s) != 13 || !(strings.HasPrefix(s, "978") || strings.HasPrefix(s, "979"))) {
		return "", false
	}
	sum := 0
	for i := 0; i < len(s); i++ {
		n := int(s[i]) - '0'
		if i == 9 && len(s) == 10 && s[i] == 'X' {
			n = 10
		} else if n < 0 || n > 9 {
			return "", false
		}
		if len(s) == 10 {
			sum += n * (10 - i)
		} else {
			sum += n * (1 + 2*(i%2))
		}
	}
	if len(s) == 10 {
		return s, sum%11 == 0
	}
	return s, sum%10 == 0
}

// ISBNChange targets exactly one catalog value. Empty Before adds a new
// identifier and empty After removes the existing one.
type ISBNChange struct{ Before, After string }

var errISBN = errors.New("Cannot safely match a single EPUB ISBN. Check for multiple identifiers or linked metadata.")

func (a *Archive) CheckISBN(change ISBNChange) error {
	_, _, err := a.p.isbnTarget(change)
	return err
}

func isbnType(s string) bool {
	return strings.EqualFold(strings.TrimSpace(s), "isbn") || s == "02" || s == "15"
}

func (p *packageDocument) isbnTarget(change ISBNChange) (*etree.Element, *etree.Element, error) {
	if change.After != "" {
		if n, ok := NormalizeISBN(change.After); !ok || n != change.After {
			return nil, nil, errors.New("Invalid ISBN.")
		}
	}
	refs := map[string][]*etree.Element{}
	for _, e := range p.metadata.ChildElements() {
		id, err := refinementID(p.PackagePath, attribute(e, "refines"))
		if err != nil {
			return nil, nil, errISBN
		}
		if id != "" {
			refs[id] = append(refs[id], e)
		}
	}
	var target, typ *etree.Element
	for _, e := range p.metadata.ChildElements() {
		if e.Tag != "identifier" || (e.NamespaceURI() != dcNS && e.NamespaceURI() != "") {
			continue
		}
		id := attribute(e, "id")
		value := strings.TrimSpace(e.Text())
		var scheme string
		for _, a := range e.Attr {
			if a.Key == "scheme" && (a.Space == "" || a.NamespaceURI() == opfNS) {
				scheme = a.Value
			}
		}
		isbn := isbnType(scheme)
		for _, r := range refs[id] {
			if attribute(r, "property") == "identifier-type" && isbnType(strings.TrimSpace(r.Text())) {
				isbn = true
			}
		}
		for _, prefix := range []string{"urn:isbn:", "isbn:"} {
			if strings.HasPrefix(strings.ToLower(value), prefix) {
				isbn = true
				value = strings.TrimSpace(value[len(prefix):])
				break
			}
		}
		if !isbn {
			continue
		}
		if id == attribute(p.doc.Root(), "unique-identifier") {
			return nil, nil, errors.New("The ISBN is the EPUB package identifier and cannot be changed.")
		}
		if target != nil || value == "" || value != change.Before || !plainText(e) || e.NamespaceURI() != dcNS || (scheme != "" && !isbnType(scheme)) {
			return nil, nil, errISBN
		}
		target = e
		for _, r := range refs[id] {
			if typ != nil || r.Tag != "meta" || r.NamespaceURI() != opfNS || attribute(r, "property") != "identifier-type" || !plainText(r) || !isbnType(strings.TrimSpace(r.Text())) {
				return nil, nil, errISBN
			}
			typ = r
		}
		if change.After == "" {
			for _, a := range e.Attr {
				if a.Space != "xmlns" && a.FullKey() != "xmlns" && a.FullKey() != "id" && !(a.Key == "scheme" && (a.Space == "" || a.NamespaceURI() == opfNS)) {
					return nil, nil, errISBN
				}
			}
			if typ != nil {
				for _, a := range typ.Attr {
					switch a.FullKey() {
					case "property", "refines", "scheme":
					default:
						return nil, nil, errISBN
					}
				}
			}
		}
	}
	if target == nil && change.Before != "" {
		return nil, nil, errISBN
	}
	return target, typ, nil
}

func (p *packageDocument) setISBN(change ISBNChange) error {
	e, typ, err := p.isbnTarget(change)
	if err != nil {
		return err
	}
	if change.After == "" {
		if e == nil {
			return errISBN
		}
		p.metadata.RemoveChild(e)
		if typ != nil {
			p.metadata.RemoveChild(typ)
		}
		return nil
	}
	if e == nil {
		e = p.metadata.CreateElement("dc:identifier")
		e.CreateAttr("xmlns:dc", dcNS)
	}
	code := "15"
	if len(change.After) == 10 {
		code = "02"
	}
	for i, a := range e.Attr {
		if a.Key == "scheme" && (a.Space == "" || a.NamespaceURI() == opfNS) && (a.Value == "02" || a.Value == "15") {
			e.Attr[i].Value = code
		}
	}
	if typ != nil && !strings.EqualFold(strings.TrimSpace(typ.Text()), "isbn") {
		typ.SetText(code)
	}
	e.SetText("urn:isbn:" + change.After)
	return nil
}

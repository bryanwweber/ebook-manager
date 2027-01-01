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

// The package identifier is never an edit target, even if it supplied
// one of the ISBNs in the draft. Write that value separately when kept.
func (a *Archive) CheckISBNs(values []string) error {
	return a.p.editISBNs(values, false)
}

var errISBN = errors.New("Cannot safely remove an EPUB ISBN with linked or unfamiliar metadata.")

func isbnType(s string) bool {
	return strings.EqualFold(s, "isbn") || s == "02" || s == "15"
}

func (p *packageDocument) editISBNs(values []string, apply bool) error {
	wanted := make(map[string]bool)
	for _, v := range values {
		if n, ok := NormalizeISBN(v); !ok || v != n || wanted[v] {
			return errors.New("Invalid or repeated ISBN.")
		}
		wanted[v] = true
	}
	refs := map[string][]*etree.Element{}
	fields := p.metadata.ChildElements()
	for _, e := range fields {
		id, err := refinementID(p.PackagePath, attribute(e, "refines"))
		if err != nil {
			return errISBN
		}
		if id != "" {
			refs[id] = append(refs[id], e)
		}
	}
	primary := attribute(p.doc.Root(), "unique-identifier")
	for _, e := range fields {
		id := attribute(e, "id")
		if id == primary || e.Tag != "identifier" || (e.NamespaceURI() != dcNS && e.NamespaceURI() != "") {
			continue
		}
		value := strings.TrimSpace(e.Text())
		var scheme string
		for _, a := range e.Attr {
			if a.Key == "scheme" && (a.Space == "" || a.NamespaceURI() == opfNS) {
				scheme = strings.TrimSpace(a.Value)
			}
		}
		isbn := isbnType(scheme)
		for _, r := range refs[id] {
			if r.Tag == "meta" && r.NamespaceURI() == opfNS && attribute(r, "property") == "identifier-type" && isbnType(strings.TrimSpace(r.Text())) {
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
		if wanted[value] {
			delete(wanted, value)
			continue
		}
		if e.NamespaceURI() != dcNS || !plainText(e) || scheme != "" && !isbnType(scheme) || !removableISBN(e, refs[id]) {
			return errISBN
		}
		if apply {
			p.metadata.RemoveChild(e)
			for _, r := range refs[id] {
				p.metadata.RemoveChild(r)
			}
		}
	}
	if apply {
		for _, v := range values {
			if wanted[v] {
				e := p.metadata.CreateElement("dc:identifier")
				e.CreateAttr("xmlns:dc", dcNS)
				e.SetText("urn:isbn:" + v)
			}
		}
	}
	return nil
}

func removableISBN(e *etree.Element, refs []*etree.Element) bool {
	for _, a := range e.Attr {
		if a.Space != "xmlns" && a.FullKey() != "xmlns" && a.FullKey() != "id" && !(a.Key == "scheme" && (a.Space == "" || a.NamespaceURI() == opfNS)) {
			return false
		}
	}
	for _, r := range refs {
		if r.Tag != "meta" || r.NamespaceURI() != opfNS || attribute(r, "property") != "identifier-type" || !plainText(r) || !isbnType(strings.TrimSpace(r.Text())) {
			return false
		}
		for _, a := range r.Attr {
			switch a.FullKey() {
			case "property", "refines", "scheme":
			default:
				return false
			}
		}
	}
	return true
}

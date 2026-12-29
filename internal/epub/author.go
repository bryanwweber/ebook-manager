package epub

import (
	"cmp"
	"errors"
	"strings"

	"github.com/beevik/etree"
)

// Author identifies an existing credit by its exact display name. Supply
// Original when correcting a name to retain its ID and linked metadata.
type Author struct {
	Name, Sort, Original string
}

var errAuthor = errors.New("cannot safely identify or replace EPUB author credits")

// IsAuthor applies the same role rules during catalog import and editing.
func IsAuthor(tag, role string) bool {
	role = strings.ToLower(strings.TrimSpace(role))
	return role == "aut" || role == "author" || (role == "" && tag == "creator")
}

type credit struct {
	person, sort *etree.Element
	refs         []*etree.Element
}

// Keep links and unfamiliar refinements with the person they describe.
// Refuse deletion when it would also delete unrelated or linked metadata.
func (c credit) removable() bool {
	for _, a := range c.person.Attr {
		if a.Space == "xmlns" || a.FullKey() == "xmlns" || a.FullKey() == "id" || a.FullKey() == "xml:lang" ||
			((a.Space == "" || a.NamespaceURI() == opfNS) && (a.Key == "role" || a.Key == "file-as")) {
			continue
		}
		return false
	}
	for _, r := range c.refs {
		prop := attribute(r, "property")
		if r.Tag != "meta" || r.NamespaceURI() != opfNS || (prop != "role" && prop != "file-as") {
			return false
		}
		for _, a := range r.Attr {
			switch a.FullKey() {
			case "refines", "property", "scheme":
			default:
				return false
			}
		}
	}
	return true
}

func authorCredit(e *etree.Element, refs []*etree.Element) (credit, bool, error) {
	c := credit{person: e, refs: refs}
	var role, refined string
	for _, a := range e.Attr {
		if a.Key == "role" && (a.Space == "" || a.NamespaceURI() == opfNS) {
			if role != "" {
				return c, false, errAuthor
			}
			role = a.Value
		}
	}
	var sequence bool
	for _, r := range refs {
		if r.Tag != "meta" || r.NamespaceURI() != opfNS {
			continue
		}
		switch attribute(r, "property") {
		case "role":
			if refined != "" || !plainText(r) || strings.TrimSpace(r.Text()) == "" {
				return c, false, errAuthor
			}
			refined = r.Text()
		case "file-as":
			if c.sort != nil || !plainText(r) {
				return c, false, errAuthor
			}
			c.sort = r
		case "display-seq":
			sequence = true
		}
	}
	author := IsAuthor(e.Tag, cmp.Or(refined, role))
	if role != "" && IsAuthor(e.Tag, role) != author {
		return c, false, errAuthor
	}
	if author && (sequence || !plainText(e) || strings.TrimSpace(e.Text()) == "") {
		return c, false, errAuthor
	}
	return c, author, nil
}

func (p *packageDocument) setAuthors(authors []Author) error {
	refs := make(map[string][]*etree.Element)
	reserved := make(map[string]bool)
	var legacy []*etree.Element
	fields := p.metadata.ChildElements()
	for _, e := range fields {
		if (e.Tag == "meta" || e.Tag == "creator" || e.Tag == "contributor") && e.NamespaceURI() == "" {
			return errAuthor
		}
		id, err := refinementID(p.PackagePath, attribute(e, "refines"))
		if err != nil {
			return err
		}
		if id != "" {
			refs[id] = append(refs[id], e)
			reserved[id] = true
		}
		if e.Tag == "meta" && e.NamespaceURI() == opfNS && strings.EqualFold(attribute(e, "name"), "calibre:author_sort") {
			if id != "" || attribute(e, "property") != "" || attribute(e, "id") != "" || !plainText(e) {
				return errAuthor
			}
			legacy = append(legacy, e)
		}
	}
	existing := make(map[string]credit)
	var first etree.Token
	for _, e := range fields {
		if (e.Tag != "creator" && e.Tag != "contributor") || e.NamespaceURI() != dcNS {
			continue
		}
		c, author, err := authorCredit(e, refs[attribute(e, "id")])
		if err != nil {
			return err
		}
		if !author {
			continue
		}
		name := strings.TrimSpace(e.Text())
		if existing[name].person != nil {
			return errAuthor
		}
		existing[name] = c
		if first == nil {
			first = e
		}
	}

	ordered := make([]credit, len(authors))
	sorts := make([]string, len(authors))
	seen := make(map[string]bool)
	for i, a := range authors {
		if strings.TrimSpace(a.Name) == "" || a.Name != strings.TrimSpace(a.Name) || !ValidText(a.Name) || !ValidText(a.Sort) || seen[a.Name] {
			return errAuthor
		}
		seen[a.Name] = true
		key := cmp.Or(a.Original, a.Name)
		c, found := existing[key]
		if !found && a.Original != "" {
			return errAuthor
		}
		delete(existing, key)
		ordered[i] = c
		sorts[i] = cmp.Or(strings.TrimSpace(a.Sort), a.Name)
	}
	for _, c := range existing {
		if !c.removable() {
			return errAuthor
		}
	}

	// Move whole nodes into the requested order at the first author slot.
	marker := etree.NewElement("marker")
	p.metadata.InsertChild(first, marker)
	for _, c := range existing {
		p.metadata.RemoveChild(c.person)
		for _, r := range c.refs {
			p.metadata.RemoveChild(r)
		}
	}
	for i, c := range ordered {
		e := c.person
		if e == nil {
			e = etree.NewElement("dc:creator")
			e.CreateAttr("xmlns:dc", dcNS)
		}
		p.metadata.InsertChild(marker, e)
		e.SetText(authors[i].Name)
		hasSort := updateSortAttributes(e, sorts[i])
		if c.sort != nil {
			c.sort.SetText(sorts[i])
		}
		if p.Version == "3.0" && c.sort == nil {
			p.addSort(e, "author", sorts[i], reserved)
		} else if p.Version == "2.0" && !hasSort {
			// A local binding must not change an existing prefix's meaning.
			prefix := "opf"
			used := map[string]bool{e.Space: true}
			for _, a := range e.Attr {
				used[a.Space] = true
				if a.Space == "xmlns" {
					used[a.Key] = true
				}
			}
			for used[prefix] {
				prefix += "x"
			}
			e.CreateAttr("xmlns:"+prefix, opfNS)
			e.CreateAttr(prefix+":file-as", sorts[i])
		}
	}
	p.metadata.RemoveChild(marker)
	for _, e := range legacy {
		if len(authors) == 0 {
			p.metadata.RemoveChild(e)
		} else {
			e.CreateAttr("content", strings.Join(sorts, " & "))
		}
	}
	return nil
}

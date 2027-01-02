package epub

import (
	"errors"
	"strconv"
	"strings"

	"github.com/beevik/etree"
)

var errAmbiguousTitle = errors.New("cannot safely identify the primary EPUB title or its sort value")

// setTitle changes only the primary title and its sort metadata in the
// working tree. Archive writing and the publication timestamp are separate.
func (p *packageDocument) setTitle(value, sort string) error {
	return p.editTitle(value, sort, true)
}

func (a *Archive) CheckTitle(value, sort string) error {
	return a.p.editTitle(value, sort, false)
}

func (p *packageDocument) editTitle(value, sort string, apply bool) error {
	if strings.TrimSpace(value) == "" {
		return errors.New("empty EPUB title")
	}
	if sort == "" {
		sort = value
	}
	var titles, legacy []*etree.Element
	types := make(map[string]string)
	sorts := make(map[string]*etree.Element)
	reserved := make(map[string]bool)
	for _, e := range p.metadata.ChildElements() {
		// The importer also accepts legacy unqualified fields. Do not
		// leave one behind that could override the edited title or sort.
		if (e.Tag == "title" || e.Tag == "meta") && e.NamespaceURI() == "" {
			return errAmbiguousTitle
		}
		// An existing refinement must never become attached to a newly named title.
		id, err := refinementID(p.PackagePath, attribute(e, "refines"))
		if err != nil {
			return errAmbiguousTitle
		}
		if id != "" {
			reserved[id] = true
		}
		if e.Tag == "title" && e.NamespaceURI() == dcNS {
			titles = append(titles, e)
			continue
		}
		if e.Tag != "meta" || e.NamespaceURI() != opfNS {
			continue
		}
		if strings.EqualFold(attribute(e, "name"), "calibre:title_sort") {
			legacy = append(legacy, e)
		}
		target := p.ids[id]
		if target == nil || target.Tag != "title" || target.NamespaceURI() != dcNS {
			continue
		}
		switch attribute(e, "property") {
		case "title-type":
			if _, exists := types[id]; exists || !plainText(e) {
				return errAmbiguousTitle
			}
			types[id] = strings.TrimSpace(e.Text())
		case "file-as":
			if sorts[id] != nil || !plainText(e) {
				return errAmbiguousTitle
			}
			sorts[id] = e
		}
	}

	var title *etree.Element
	for _, e := range titles {
		kind := types[attribute(e, "id")]
		if kind == "main" || (kind == "" && len(titles) == 1) {
			if title != nil {
				return errAmbiguousTitle
			}
			title = e
		}
	}
	if len(titles) > 0 && (title == nil || !plainText(title)) {
		return errAmbiguousTitle
	}
	if !apply {
		return nil
	}
	if len(titles) == 0 {
		title = p.metadata.CreateElement("dc:title")
		title.CreateAttr("xmlns:dc", dcNS)
	}
	title.SetText(value)

	// Some books also carry the older OPF attribute. Keep it consistent
	// without changing similarly named extension attributes.
	updateSortAttributes(title, sort)
	id := attribute(title, "id")
	if e := sorts[id]; e != nil {
		e.SetText(sort)
	} else if p.Version == "3.0" {
		p.addSort(title, "title", sort, reserved)
	}
	if p.Version == "2.0" && len(legacy) == 0 {
		e := p.newMeta()
		e.CreateAttr("name", "calibre:title_sort")
		legacy = append(legacy, e)
	}
	for _, e := range legacy {
		e.CreateAttr("content", sort)
	}
	return nil
}

func (p *packageDocument) newMeta() *etree.Element {
	e := p.metadata.CreateElement("meta")
	e.Space = p.metadata.Space
	return e
}

// etree.SetText only replaces leading character data. Reject mixed content
// rather than leaving an old suffix or dropping nested markup.
func plainText(e *etree.Element) bool {
	for _, token := range e.Child {
		if _, ok := token.(*etree.CharData); !ok {
			return false
		}
	}
	return true
}

// Only modify sorting attributes that the package reader recognizes.
func updateSortAttributes(e *etree.Element, value string) bool {
	found := false
	for i, a := range e.Attr {
		if a.Key == "file-as" && (a.Space == "" || a.NamespaceURI() == opfNS) {
			e.Attr[i].Value = value
			found = true
		}
	}
	return found
}

func (p *packageDocument) addSort(target *etree.Element, base, value string, reserved map[string]bool) {
	id := attribute(target, "id")
	if id == "" {
		id = base
		for n := 2; p.ids[id] != nil || reserved[id]; n++ {
			id = base + "-" + strconv.Itoa(n)
		}
		target.CreateAttr("id", id)
		p.ids[id] = target
	}
	e := p.newMeta()
	e.CreateAttr("refines", "#"+id)
	e.CreateAttr("property", "file-as")
	e.SetText(value)
}

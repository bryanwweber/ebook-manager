package epub

import (
	"cmp"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/beevik/etree"
)

// Series replaces a membership. Original identifies the previous name for
// a rename. Position is a decimal string so zero differs from omission.
// EPUB 2 can store one series and its position, but not a separate sort.
type Series struct {
	Name, Sort, Position, Original string
}

var errSeries = errors.New("cannot safely edit EPUB series metadata")

// DecimalPosition normalizes a nonnegative volume or an omitted value.
// Reject values that cannot round-trip through a float64.
func DecimalPosition(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", true
	}
	whole, fraction, dot := strings.Cut(s, ".")
	if whole == "" || (dot && fraction == "") {
		return "", false
	}
	for _, r := range whole + fraction {
		if r < '0' || r > '9' {
			return "", false
		}
	}
	whole = strings.TrimLeft(whole, "0")
	if whole == "" {
		whole = "0"
	}
	s = whole
	if f := strings.TrimRight(fraction, "0"); f != "" {
		s += "." + f
	}
	v, err := strconv.ParseFloat(s, 64)
	return s, err == nil && strconv.FormatFloat(v, 'f', -1, 64) == s
}

const (
	seriesName  = "calibre:series"
	seriesIndex = "calibre:series_index"
)

type collection struct {
	name, kind, sort, position *etree.Element
	linked                     bool
}

// Only delete fields whose whole meaning is represented by the editor.
func simpleField(e *etree.Element, allowed ...string) bool {
	if e == nil {
		return true
	}
	for _, a := range e.Attr {
		if !slices.Contains(allowed, a.FullKey()) {
			return false
		}
	}
	return plainText(e)
}

func (c collection) removable() bool {
	return !c.linked && simpleField(c.name, "property", "id") &&
		simpleField(c.kind, "refines", "property") && simpleField(c.sort, "refines", "property") &&
		simpleField(c.position, "refines", "property")
}

func readCollection(e *etree.Element, refs []*etree.Element) (collection, error) {
	c := collection{name: e}
	for _, r := range refs {
		if r.Tag != "meta" || r.NamespaceURI() != opfNS {
			c.linked = true
			continue
		}
		var field **etree.Element
		switch attribute(r, "property") {
		case "collection-type":
			field = &c.kind
		case "file-as":
			field = &c.sort
		case "group-position":
			field = &c.position
		default:
			c.linked = true
			continue
		}
		if *field != nil || !plainText(r) || attribute(r, "name") != "" {
			return c, errSeries
		}
		*field = r
	}
	return c, nil
}

type seriesFields struct {
	legacy   map[string]*etree.Element
	existing map[string]collection
	reserved map[string]bool
}

func (p *packageDocument) readSeries() (seriesFields, error) {
	legacy := make(map[string]*etree.Element)
	refs := make(map[string][]*etree.Element)
	reserved := make(map[string]bool)
	fields := p.metadata.ChildElements()
	for _, e := range fields {
		id, err := refinementID(p.PackagePath, attribute(e, "refines"))
		if err != nil {
			return seriesFields{}, err
		}
		if id != "" {
			refs[id] = append(refs[id], e)
			reserved[id] = true
		}
		if e.Tag != "meta" {
			continue
		}
		if e.NamespaceURI() == "" {
			return seriesFields{}, errSeries
		}
		if e.NamespaceURI() != opfNS {
			continue
		}
		key := strings.ToLower(attribute(e, "name"))
		if key == seriesName || key == seriesIndex {
			if legacy[key] != nil || !simpleField(e, "name", "content") || strings.TrimSpace(e.Text()) != "" {
				return seriesFields{}, errSeries
			}
			legacy[key] = e
		}
	}
	existing := make(map[string]collection)
	for _, e := range fields {
		if e.Tag != "meta" || e.NamespaceURI() != opfNS || attribute(e, "property") != "belongs-to-collection" {
			continue
		}
		id := attribute(e, "id")
		c, err := readCollection(e, refs[id])
		if err != nil {
			return seriesFields{}, err
		}
		if c.kind == nil || strings.TrimSpace(c.kind.Text()) != "series" {
			continue
		}
		name := strings.TrimSpace(e.Text())
		if p.Version != "3.0" || !plainText(e) || name == "" || existing[name].name != nil || attribute(e, "refines") != "" || attribute(c.kind, "scheme") != "" {
			return seriesFields{}, errSeries
		}
		if c.position != nil && strings.Count(c.position.Text(), ".") > 1 {
			return seriesFields{}, errSeries
		}
		existing[name] = c
	}

	return seriesFields{legacy, existing, reserved}, nil
}

func (p *packageDocument) setSeries(input []Series) error {
	if p.Version == "2.0" && len(input) > 1 {
		return errSeries
	}
	fields, err := p.readSeries()
	if err != nil {
		return err
	}
	legacy, existing := fields.legacy, fields.existing
	// Keep any existing Calibre mirror attached to the same series even
	// when the catalog returns memberships in a different order.
	var prior string
	if e := legacy[seriesName]; e != nil {
		prior = strings.TrimSpace(attribute(e, "content"))
	}
	mirror := -1
	values := slices.Clone(input)
	matched := make([]collection, len(values))
	seen := make(map[string]bool)
	for i, s := range values {
		if s.Name == "" || strings.TrimSpace(s.Name) != s.Name || seen[s.Name] || !ValidText(s.Name) || !ValidText(s.Sort) {
			return errSeries
		}
		seen[s.Name] = true
		key := cmp.Or(s.Original, s.Name)
		if key == prior {
			if mirror >= 0 {
				return errSeries
			}
			mirror = i
		}
		c, ok := existing[key]
		if !ok && s.Original != "" && key != prior {
			return errSeries
		}
		delete(existing, key)
		matched[i] = c
		position, err := c.volume(p.Version, s.Position)
		if err != nil {
			return err
		}
		values[i].Position = position
		values[i].Sort = cmp.Or(strings.TrimSpace(s.Sort), s.Name)
	}
	for _, c := range existing {
		if !c.removable() {
			return errSeries
		}
	}

	if p.Version == "2.0" || len(legacy) > 0 {
		var s Series
		if len(values) > 0 {
			if mirror < 0 {
				mirror = 0
			}
			s = values[mirror]
		}
		p.setLegacySeries(legacy[seriesName], seriesName, s.Name)
		p.setLegacySeries(legacy[seriesIndex], seriesIndex, s.Position)
	}
	for _, c := range existing {
		for _, e := range []*etree.Element{c.name, c.kind, c.sort, c.position} {
			if e != nil {
				p.metadata.RemoveChild(e)
			}
		}
	}
	if p.Version == "3.0" {
		for i, s := range values {
			p.writeSeries(matched[i], s, fields.reserved)
		}
	}
	return nil
}

func (p *packageDocument) setLegacySeries(e *etree.Element, key, value string) {
	if value == "" {
		if e != nil {
			p.metadata.RemoveChild(e)
		}
		return
	}
	if e == nil {
		e = p.newMeta()
		e.CreateAttr("name", key)
	}
	e.CreateAttr("content", value)
}

func (p *packageDocument) writeSeries(c collection, s Series, reserved map[string]bool) {
	if c.name == nil {
		c.name = p.newMeta()
		c.name.CreateAttr("property", "belongs-to-collection")
	}
	c.name.SetText(s.Name)
	updateSortAttributes(c.name, s.Sort)
	if c.sort == nil {
		p.addSort(c.name, "series", s.Sort, reserved)
	} else {
		c.sort.SetText(s.Sort)
	}
	ref := "#" + attribute(c.name, "id")
	if c.kind == nil {
		e := p.newMeta()
		e.CreateAttr("refines", ref)
		e.CreateAttr("property", "collection-type")
		e.SetText("series")
	}
	if s.Position == "" {
		if c.position != nil {
			p.metadata.RemoveChild(c.position)
		}
		return
	}
	if c.position == nil {
		c.position = p.newMeta()
		c.position.CreateAttr("refines", ref)
		c.position.CreateAttr("property", "group-position")
	}
	c.position.SetText(s.Position)
}

func (c collection) volume(version, input string) (string, error) {
	position, valid := DecimalPosition(input)
	if !valid {
		return "", errSeries
	}
	// A dotted EPUB 3 position may encode volume and issue. Preserve
	// its spelling when an unrelated field changes.
	if c.position != nil {
		raw := strings.TrimSpace(c.position.Text())
		old, ok := DecimalPosition(raw)
		if !ok {
			return "", errSeries
		}
		if old == position && position != "" {
			position = raw
		}
	}
	if version == "3.0" && position != "" && !strings.Contains(position, ".") {
		if _, err := strconv.ParseUint(position, 10, 32); err != nil {
			return "", errSeries
		}
	}
	if position == "" && !simpleField(c.position, "refines", "property") {
		return "", errSeries
	}
	return position, nil
}

// Package metadata reads bibliographic data from local book files.
package metadata

import (
	"cmp"
	"errors"
	"io"
	"math"
	"strconv"
	"strings"
	"time"

	"golang.org/x/text/language"
)

type SortableName struct {
	Name, Sort string
}

type Series struct {
	SortableName
	Position     *float64
	PositionText string
}

type Identifier struct {
	Type, Value string
}

type Metadata struct {
	Title, TitleSort, Description, Publisher, PublicationDate string
	Authors                                                   []SortableName
	Series                                                    []Series
	Languages                                                 []string
	Identifiers                                               []Identifier
	PageCount                                                 int
	Rating                                                    *int
	Cover                                                     []byte
	CoverExt                                                  string
}

const maxXML = 4 << 20

func (m *Metadata) setRating(value string) {
	if v, err := strconv.ParseFloat(value, 64); err == nil && v >= 0 && v <= 10 && float64(int(v)) == v {
		rating := int(v)
		m.Rating = &rating
	}
}

// Extract uses ReaderAt so hashing and extraction can share an open file.
// No links or external resources referenced by a document are fetched.
func Extract(r io.ReaderAt, size int64, format string) (m Metadata, err error) {
	switch strings.ToUpper(format) {
	case "EPUB":
		return extractEPUB(r, size)
	case "PDF":
		return pdf(io.NewSectionReader(r, 0, size))
	default:
		return m, errors.New("unsupported metadata format")
	}
}

func readLimited(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if int64(len(data)) > limit {
		return nil, errors.New("oversized metadata")
	}
	return data, err
}

func (m *Metadata) addLanguage(value string) {
	// Match Calibre's three-letter language codes.
	if tag, err := language.Parse(value); err == nil {
		base, _, _ := tag.Raw()
		if code := base.ISO3(); code != "" && code != "und" {
			m.Languages = append(m.Languages, code)
		}
	}
}

func (m *Metadata) addIdentifier(scheme, value string) {
	value = strings.TrimSpace(value)
	scheme = strings.ToLower(strings.TrimSpace(scheme))
	if strings.HasPrefix(strings.ToLower(value), "urn:") {
		kind, id, ok := strings.Cut(value[4:], ":")
		if ok && kind != "" {
			scheme, value = strings.ToLower(kind), strings.TrimSpace(id)
		}
	}
	if kind, id, ok := strings.Cut(value, ":"); ok && (strings.EqualFold(kind, "isbn") || strings.EqualFold(kind, "doi")) {
		scheme, value = strings.ToLower(kind), strings.TrimSpace(id)
	}
	if value != "" {
		m.Identifiers = append(m.Identifiers, Identifier{cmp.Or(scheme, "other"), value})
	}
}

func (m *Metadata) addSeries(name, sort, position string) {
	if name == "" {
		return
	}
	s := Series{SortableName: SortableName{name, sort}}
	if n, err := strconv.ParseFloat(position, 64); err == nil && !math.IsInf(n, 0) && !math.IsNaN(n) {
		s.Position = &n
		s.PositionText = position
	}
	m.Series = append(m.Series, s)
}

// Keep partial publication dates at their original precision.
func publicationDate(value string) string {
	value, _, _ = strings.Cut(value, "T")
	for _, layout := range []string{"2006-01-02", "2006-01", "2006"} {
		if d, err := time.Parse(layout, value); err == nil && d.Year() > 101 {
			return value
		}
	}
	return ""
}

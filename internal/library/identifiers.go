package library

import (
	"context"
	"database/sql"
	"strconv"
	"strings"

	"github.com/bryanwweber/ebook-manager/internal/epub"
)

// Keep IDs as text throughout the draft, including in the review digest.
type BookIDs struct {
	ISBN, HardcoverBook, HardcoverEdition string
}

func (ids *BookIDs) field(kind string) *string {
	switch kind {
	case "isbn":
		return &ids.ISBN
	case "hardcover_book":
		return &ids.HardcoverBook
	case "hardcover_edition":
		return &ids.HardcoverEdition
	}
	return nil
}

func (p *EditPreview) checkIDs(ids *BookIDs) error {
	for _, kind := range []string{"isbn", "hardcover_book", "hardcover_edition"} {
		value := ids.field(kind)
		old := *p.Before.Draft.IDs.field(kind)
		if *value == old {
			continue
		}
		*value = strings.TrimSpace(*value)
		if *value != "" {
			if kind == "isbn" {
				n, ok := epub.NormalizeISBN(*value)
				if !ok {
					return &FieldError{"ISBN", "enter an ISBN-10 or ISBN-13 with a valid checksum"}
				}
				*value = n
			} else {
				id, err := strconv.ParseUint(*value, 10, 31)
				if err != nil || id == 0 {
					return &FieldError{kind, "enter a positive numeric Hardcover ID"}
				}
				*value = strconv.FormatUint(id, 10)
			}
		}
		if *value == old {
			continue
		}
		// Imports can carry multiple ISBNs. Never pick a winner or remove
		// extra values just because the form has a single slot.
		for _, item := range p.Before.Identifiers {
			if item.Type == kind && item.Value != old {
				return &FieldError{kind, "multiple catalog values exist. Leave this field unchanged"}
			}
		}
		p.Changed = append(p.Changed, kind)
	}
	return nil
}

func (p EditPreview) ISBNChange() *epub.ISBNChange {
	before, after := p.Before.Draft.IDs.ISBN, p.After.IDs.ISBN
	if before == after {
		return nil
	}
	return &epub.ISBNChange{Before: before, After: after}
}

func (p EditPreview) saveIDs(ctx context.Context, tx *sql.Tx) error {
	for _, kind := range p.Changed {
		value := p.After.IDs.field(kind)
		if value == nil {
			continue
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM identifiers WHERE book_id=? AND type=?", p.Before.ID, kind); err != nil {
			return err
		}
		if *value != "" {
			if _, err := tx.ExecContext(ctx, "INSERT INTO identifiers(book_id,type,value) VALUES(?,?,?)", p.Before.ID, kind, *value); err != nil {
				return err
			}
		}
	}
	return nil
}

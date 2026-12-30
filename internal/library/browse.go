package library

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"golang.org/x/text/cases"
)

// Summary counts downloadable books once per view, even with multiple files or authors.
type Summary struct {
	Total, Authors, Series, Ratings int
	Updated                         time.Time
}

func (db *DB) Summary(ctx context.Context) (Summary, error) {
	var s Summary
	var updated string
	err := db.QueryRowContext(ctx, `SELECT count(*),
        count(*) FILTER (WHERE EXISTS (SELECT 1 FROM book_authors WHERE book_id=b.id)),
        count(*) FILTER (WHERE EXISTS (SELECT 1 FROM book_series WHERE book_id=b.id)),
        count(rating), coalesce(max(last_modified),'1970-01-01T00:00:00Z')
        FROM books b WHERE EXISTS (SELECT 1 FROM files WHERE book_id=b.id)`).Scan(&s.Total, &s.Authors, &s.Series, &s.Ratings, &updated)
	if err != nil {
		return s, err
	}
	s.Updated, err = time.Parse(time.RFC3339Nano, updated)
	return s, err
}

type Group struct {
	ID         int64
	Name, Sort string
	Count      int
	Updated    time.Time
}

func (db *DB) Groups(ctx context.Context, kind string) ([]Group, error) {
	var query string
	switch kind {
	case "authors":
		query = `SELECT a.id,a.name,a.sort_name,count(*),max(b.last_modified)
        FROM authors a JOIN book_authors ba ON ba.author_id=a.id JOIN books b ON b.id=ba.book_id
        WHERE EXISTS (SELECT 1 FROM files WHERE book_id=b.id) GROUP BY a.id ORDER BY a.id`
	case "series":
		query = `SELECT s.id,s.name,s.sort_name,count(*),max(b.last_modified)
        FROM series s JOIN book_series bs ON bs.series_id=s.id JOIN books b ON b.id=bs.book_id
        WHERE EXISTS (SELECT 1 FROM files WHERE book_id=b.id) GROUP BY s.id ORDER BY s.id`
	case "ratings":
		query = `SELECT rating,'','',count(*),max(last_modified) FROM books b
        WHERE rating IS NOT NULL AND EXISTS (SELECT 1 FROM files WHERE book_id=b.id)
        GROUP BY rating ORDER BY rating DESC`
	default:
		return nil, fmt.Errorf("unknown group %q", kind)
	}
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var groups []Group
	fold := cases.Fold()
	for rows.Next() {
		var g Group
		var updated string
		if err := rows.Scan(&g.ID, &g.Name, &g.Sort, &g.Count, &updated); err != nil {
			return nil, err
		}
		g.Updated, err = time.Parse(time.RFC3339Nano, updated)
		if err != nil {
			return nil, err
		}
		g.Sort = fold.String(g.Sort)
		groups = append(groups, g)
	}
	slices.SortStableFunc(groups, func(a, b Group) int { return strings.Compare(a.Sort, b.Sort) })
	return groups, rows.Err()
}

type Book struct {
	HasCover                 bool
	ID, Title, Sort, Authors string
	Updated, Added           time.Time
	Position                 *float64
	Files                    []File
}

type File struct {
	ID, Format, Path string
	Size             int64
}

func (db *DB) Books(ctx context.Context) ([]Book, error) {
	return db.Browse(ctx, "titles", 0, "")
}

// Browse selects a book listing. Each view uses a compile-time SQL string.
// Fold text in Go because SQLite NOCASE handles only ASCII.
func (db *DB) Browse(ctx context.Context, kind string, id int64, search string) ([]Book, error) {
	const (
		fields    = `SELECT b.id, b.title, b.title_sort, b.last_modified,b.date_added,b.cover_path IS NOT NULL,`
		bookFiles = `,
			coalesce((SELECT group_concat(a.name, ' & ' ORDER BY ba.position)
			FROM book_authors ba JOIN authors a ON a.id=ba.author_id WHERE ba.book_id=b.id), ''),
			f.id, f.format, f.size_bytes
			FROM books b JOIN files f ON f.book_id=b.id `
		listing = fields + "NULL,''" + bookFiles
		order   = " ORDER BY b.id, f.format"
	)
	var query string
	var args []any
	switch kind {
	case "authors":
		query = listing + "JOIN book_authors selected ON selected.book_id=b.id AND selected.author_id=?" + order
		args = append(args, id)
	case "series":
		query = fields + "selected.position,''" + bookFiles +
			"JOIN book_series selected ON selected.book_id=b.id AND selected.series_id=?" + order
		args = append(args, id)
	case "ratings":
		query = listing + "WHERE b.rating=?" + order
		args = append(args, id)
	case "search":
		query = fields + `NULL,(SELECT coalesce(group_concat(s.name,char(10)),'')
			FROM book_series bs JOIN series s ON s.id=bs.series_id WHERE bs.book_id=b.id)` + bookFiles + order
	case "titles", "recent":
		query = listing + order
	default:
		return nil, fmt.Errorf("unknown view %q", kind)
	}
	fold := cases.Fold()
	search = fold.String(search)
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var books []Book
	for rows.Next() {
		var b Book
		var f File
		var updated, added, names string
		if err := rows.Scan(&b.ID, &b.Title, &b.Sort, &updated, &added, &b.HasCover, &b.Position, &names, &b.Authors, &f.ID, &f.Format, &f.Size); err != nil {
			return nil, err
		}
		if kind == "search" && !strings.Contains(fold.String(b.Title+"\n"+b.Authors+"\n"+names), search) {
			continue
		}
		if len(books) == 0 || books[len(books)-1].ID != b.ID {
			b.Updated, err = time.Parse(time.RFC3339Nano, updated)
			if err != nil {
				return nil, err
			}
			b.Added, err = time.Parse(time.RFC3339Nano, added)
			if err != nil {
				return nil, err
			}
			b.Sort = fold.String(b.Sort)
			books = append(books, b)
		}
		last := &books[len(books)-1]
		last.Files = append(last.Files, f)
	}
	slices.SortStableFunc(books, func(a, b Book) int {
		if kind == "recent" && !a.Added.Equal(b.Added) {
			return b.Added.Compare(a.Added)
		}
		if kind == "series" {
			if a.Position == nil && b.Position != nil {
				return 1
			}
			if b.Position == nil && a.Position != nil {
				return -1
			}
			if a.Position != nil && *a.Position != *b.Position {
				return cmp.Compare(*a.Position, *b.Position)
			}
		}
		return strings.Compare(a.Sort, b.Sort)
	})
	return books, rows.Err()
}

import hashlib
import sqlite3
import tempfile
import unittest
import uuid
from contextlib import closing
from pathlib import Path
from unittest.mock import patch

import import_calibre

BOOK = "5f031dcf-e14a-462e-84ba-a91ded7770dc"


def fixture(root):
    directory = root / "Author/Title (5)"
    directory.mkdir(parents=True)
    (directory / "sample.epub").write_bytes(b"sample book")
    (directory / "other.pdf").write_bytes(b"pdf")
    (directory / "cover.jpg").write_bytes(b"cover")
    with closing(sqlite3.connect(root / "metadata.db")) as db:
        db.executescript(f"""
            CREATE TABLE books AS SELECT 5 id, '{BOOK}' uuid, 'The Title' title,
                'Title, The' sort, '2020-03-01 01:02:03+01:00' timestamp,
                '2021-02-02 01:02:03' last_modified, '0101-01-01' pubdate,
                0.5 series_index, 'Author/Title (5)' path, 1 has_cover;
            CREATE TABLE authors (id, name, sort);
            INSERT INTO authors VALUES (1, 'Second', NULL), (2, 'A Person| Jr.', 'Person, A');
            CREATE TABLE books_authors_link (id, book, author);
            INSERT INTO books_authors_link VALUES (31, 5, 1), (30, 5, 2);
            CREATE TABLE series AS SELECT 7 id, 'The Series' name, 'Series, The' sort;
            CREATE TABLE books_series_link AS SELECT 5 book, 7 series;
            CREATE TABLE comments AS SELECT 5 book, '<p>Description</p>' text;
            CREATE TABLE publishers AS SELECT 3 id, 'Press' name;
            CREATE TABLE books_publishers_link AS SELECT 5 book, 3 publisher;
            CREATE TABLE ratings AS SELECT 2 id, 9 rating;
            CREATE TABLE books_ratings_link AS SELECT 5 book, 2 rating;
            CREATE TABLE languages AS SELECT 1 id, 'eng' lang_code;
            CREATE TABLE books_languages_link AS SELECT 5 book, 1 lang_code;
            CREATE TABLE identifiers AS SELECT 5 book, 'isbn' type, '001' val;
            CREATE TABLE books_pages_link AS SELECT 5 book, 250 pages;
            CREATE TABLE data (book, format, name);
            INSERT INTO data VALUES (5,'EPUB','sample'), (5,'PDF','other'), (5,'MOBI','ignored');
        """)


class ImportTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.src = Path(tmp.name) / "Calibre #1"
        self.dest = Path(tmp.name) / "export"
        fixture(self.src)

    def change(self, sql):
        with closing(sqlite3.connect(self.src / "metadata.db")) as db:
            db.executescript(sql)

    def test_migration(self):
        original = (self.src / "metadata.db").read_bytes()
        import_calibre.migrate(self.src, self.dest, dry_run=True)
        self.assertFalse(self.dest.exists())
        import_calibre.migrate(self.src, self.dest)
        self.assertEqual(original, (self.src / "metadata.db").read_bytes())
        with closing(sqlite3.connect(self.dest / "library.db")) as db:
            self.assertEqual(db.execute("PRAGMA user_version").fetchone(), (1,))
            [(catalog_id,)] = db.execute("SELECT id FROM catalog")
            self.assertEqual(uuid.UUID(catalog_id).version, 4)
            import_calibre.ensure_catalog_id(db)
            self.assertEqual(db.execute("SELECT id FROM catalog").fetchone(), (catalog_id,))
            self.assertEqual(
                db.execute("SELECT * FROM books").fetchone(),
                (
                    BOOK,
                    "The Title",
                    "Title, The",
                    "<p>Description</p>",
                    "Press",
                    None,
                    "2020-03-01T00:02:03.000000Z",
                    "2021-02-02T01:02:03.000000Z",
                    9,
                    250,
                    f"covers/{BOOK}.jpg",
                ),
            )
            self.assertEqual((self.dest / f"covers/{BOOK}.jpg").read_bytes(), b"cover")
            self.assertEqual(
                db.execute("""
                SELECT name, sort_name FROM book_authors JOIN authors ON author_id=id ORDER BY position
            """).fetchall(),
                [("A Person, Jr.", "Person, A"), ("Second", "Second")],
            )
            self.assertEqual(
                db.execute("SELECT * FROM book_series").fetchone(), (BOOK, 7, 0.5)
            )
            self.assertEqual(
                db.execute("SELECT * FROM identifiers").fetchone(),
                (BOOK, "isbn", "001"),
            )
            self.assertEqual(
                db.execute("SELECT * FROM book_languages").fetchone(), (BOOK, "eng")
            )
            rows = db.execute(
                "SELECT format,relative_path,size_bytes,sha256 FROM files ORDER BY format"
            ).fetchall()
            self.assertEqual([r[0] for r in rows], ["EPUB", "PDF"])
            for (fmt, path, size, digest), data in zip(rows, [b"sample book", b"pdf"]):
                self.assertEqual(path, f"books/{BOOK}/book.{fmt.lower()}")
                self.assertEqual((self.dest / path).read_bytes(), data)
                self.assertEqual(
                    (size, digest), (len(data), hashlib.sha256(data).hexdigest())
                )
        with self.assertRaisesRegex(ValueError, "already exists"):
            import_calibre.migrate(self.src, self.dest)

    def test_missing_files(self):
        (self.src / "Author/Title (5)/sample.epub").unlink()
        with self.assertRaisesRegex(ValueError, "missing or empty EPUB"):
            import_calibre.migrate(self.src, self.dest)
        self.assertFalse(self.dest.exists())
        self.change("DELETE FROM data WHERE format != 'MOBI'")
        with self.assertRaisesRegex(ValueError, "no EPUB or PDF"):
            import_calibre.migrate(self.src, self.dest, dry_run=True)

    def test_unsafe_source(self):
        with self.assertRaisesRegex(ValueError, "outside"):
            import_calibre.migrate(self.src, self.src / "library")
        self.change("UPDATE books SET path='../outside'")
        with self.assertRaisesRegex(ValueError, "unsafe"):
            import_calibre.migrate(self.src, self.dest)
        self.change("UPDATE books SET path='link'")
        (self.src / "link").symlink_to(self.src / "Author/Title (5)")
        with self.assertRaisesRegex(ValueError, "symlink"):
            import_calibre.migrate(self.src, self.dest)

    def test_cleanup(self):
        with (
            patch.object(import_calibre, "copy_verified", side_effect=OSError("full")),
            self.assertRaisesRegex(OSError, "full"),
        ):
            import_calibre.migrate(self.src, self.dest)
        self.assertEqual(list(self.src.parent.iterdir()), [self.src])

    def test_older_schema(self):
        self.change(
            "DROP TABLE books_pages_link; UPDATE books SET series_index=0, has_cover=0"
        )
        import_calibre.migrate(self.src, self.dest)
        with closing(sqlite3.connect(self.dest / "library.db")) as db:
            self.assertEqual(
                db.execute("SELECT page_count,cover_path FROM books").fetchone(),
                (None, None),
            )
            self.assertEqual(
                db.execute("SELECT position FROM book_series").fetchone(), (0.0,)
            )


if __name__ == "__main__":
    unittest.main()

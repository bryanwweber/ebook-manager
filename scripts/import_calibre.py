#!/usr/bin/env python3
"""Build a new Ebook Manager library from a closed Calibre library (Python 3.11+)."""

import argparse
import hashlib
import sqlite3
import sys
import tempfile
import uuid
from collections import Counter
from contextlib import closing
from datetime import UTC, datetime
from pathlib import Path

SCHEMA = Path(__file__).resolve().parents[1] / "internal/library/schema.sql"


def source_path(root, relative):
    path = Path(relative)
    if path.anchor or ".." in path.parts:
        raise ValueError(f"unsafe Calibre path: {relative!r}")
    current = root
    for part in path.parts:
        current /= part
        if current.is_symlink():
            raise ValueError(f"symlink in Calibre path: {relative!r}")
    return current


def timestamp(value):
    date = datetime.fromisoformat(value)
    if date.tzinfo is None:
        date = date.replace(tzinfo=UTC)
    return (
        date.astimezone(UTC).isoformat(timespec="microseconds").replace("+00:00", "Z")
    )


def copy_verified(source, target):
    target.parent.mkdir(parents=True, exist_ok=True)
    digest = hashlib.sha256()
    with source.open("rb") as src, target.open("xb") as dst:
        while block := src.read(1024 * 1024):
            digest.update(block)
            dst.write(block)
    with target.open("rb") as dst:
        if hashlib.file_digest(dst, "sha256").digest() != digest.digest():
            raise ValueError(f"copy verification failed: {source}")
    return digest.hexdigest()


def inventory(db, root):
    """Validate the entire selection before copying any files."""
    files = {}
    covers = {}
    counts = Counter()
    errors = []
    for book, path, has_cover in db.execute("SELECT id, path, has_cover FROM books"):
        directory = source_path(root, path)
        files[book] = []
        for fmt, name in db.execute(
            "SELECT format, name FROM data WHERE book=?", (book,)
        ):
            fmt = fmt.upper()
            if fmt not in ("EPUB", "PDF"):
                counts["other formats skipped"] += 1
                continue
            if not name or Path(name).name != name:
                raise ValueError(f"invalid filename for Calibre book {book}")
            file = source_path(directory, f"{name}.{fmt.lower()}")
            if not file.is_file() or not file.stat().st_size:
                errors.append(f"book {book}: missing or empty {fmt}")
            files[book].append((fmt, file))
            counts[fmt] += 1
        if not files[book]:
            errors.append(f"book {book}: no EPUB or PDF")
        if has_cover:
            cover = source_path(directory, "cover.jpg")
            if cover.is_file() and cover.stat().st_size:
                covers[book] = cover
            else:
                errors.append(f"book {book}: missing or empty cover.jpg")
    print(
        f"{len(files)} books, {len(covers)} covers, {counts['EPUB']} EPUB, "
        f"{counts['PDF']} PDF, {counts['other formats skipped']} other formats skipped"
    )
    if errors:
        raise ValueError(f"{len(errors)} source errors:\n" + "\n".join(errors))
    return files, covers


def metadata(src, dst, covers):
    # Calibre uses | for literal commas in author display names.
    for table in ("authors", "series"):
        for key, name, sort in src.execute(f"SELECT id, name, sort FROM {table}"):
            if table == "authors":
                name = name.replace("|", ",")
            dst.execute(
                f"INSERT INTO {table}(id,name,sort_name) VALUES (?,?,?)",
                (key, name, sort or name),
            )

    pages = {}
    if src.execute(
        "SELECT 1 FROM sqlite_master WHERE type='table' AND name='books_pages_link'"
    ).fetchone():
        pages = dict(
            src.execute("SELECT book, pages FROM books_pages_link WHERE pages > 0")
        )

    ids = {}
    for row in src.execute("""
        SELECT b.id, b.uuid, b.title, b.sort, b.timestamp, b.last_modified,
               b.pubdate, b.series_index, c.text, p.name, r.rating
        FROM books b
        LEFT JOIN comments c ON c.book=b.id
        LEFT JOIN books_publishers_link bp ON bp.book=b.id
        LEFT JOIN publishers p ON p.id=bp.publisher
        LEFT JOIN books_ratings_link br ON br.book=b.id
        LEFT JOIN ratings r ON r.id=br.rating
    """):
        (
            book,
            raw_id,
            title,
            sort,
            added,
            modified,
            pubdate,
            position,
            description,
            publisher,
            rating,
        ) = row
        uid = ids[book] = str(uuid.UUID(raw_id or ""))
        # Calibre uses year 101 for an unknown publication date.
        published = pubdate[:10] if pubdate and pubdate[:4] > "0101" else None
        cover = f"covers/{uid}.jpg" if book in covers else None
        dst.execute(
            """
            INSERT INTO books(id,title,title_sort,description,publisher,publication_date,
                              date_added,last_modified,rating,page_count,cover_path)
            VALUES (?,?,?,?,?,?,?,?,?,?,?)
        """,
            (
                uid,
                title,
                sort or title,
                description,
                publisher,
                published,
                timestamp(added),
                timestamp(modified),
                rating,
                pages.get(book),
                cover,
            ),
        )
        authors = src.execute(
            "SELECT author FROM books_authors_link WHERE book=? ORDER BY id", (book,)
        )
        dst.executemany(
            "INSERT INTO book_authors VALUES (?,?,?)",
            ((uid, author, order) for order, (author,) in enumerate(authors)),
        )
        series = src.execute(
            "SELECT series FROM books_series_link WHERE book=?", (book,)
        )
        dst.executemany(
            "INSERT INTO book_series VALUES (?,?,?)",
            ((uid, key, position) for (key,) in series),
        )

    languages = src.execute("""
        SELECT bl.book, l.lang_code FROM books_languages_link bl JOIN languages l ON l.id=bl.lang_code
    """)
    dst.executemany(
        "INSERT INTO book_languages VALUES (?,?)",
        ((ids[book], language) for book, language in languages),
    )
    identifiers = src.execute("SELECT book, type, val FROM identifiers")
    dst.executemany(
        "INSERT INTO identifiers VALUES (?,?,?)",
        ((ids[book], kind, value) for book, kind, value in identifiers),
    )
    return ids


def ensure_catalog_id(dst):
    if dst.execute("SELECT id FROM catalog").fetchone() is None:
        dst.execute("INSERT INTO catalog (id) VALUES (?)", (str(uuid.uuid4()),))


def build(src, files, covers, output):
    database = output / "library.db" if output else ":memory:"
    with closing(sqlite3.connect(database)) as dst:
        dst.execute("PRAGMA foreign_keys=ON")
        dst.executescript(SCHEMA.read_text(encoding="utf-8"))
        with dst:
            ensure_catalog_id(dst)
            ids = metadata(src, dst, covers)
            for book, formats in files.items():
                uid = ids[book]
                if output and book in covers:
                    copy_verified(covers[book], output / "covers" / f"{uid}.jpg")
                for fmt, source in formats:
                    relative = f"books/{uid}/book.{fmt.lower()}"
                    size = source.stat().st_size
                    digest = (
                        copy_verified(source, output / relative) if output else "0" * 64
                    )
                    if output and (output / relative).stat().st_size != size:
                        raise ValueError(f"file changed during import: {source}")
                    dst.execute(
                        """
                        INSERT INTO files(id,book_id,format,relative_path,size_bytes,sha256)
                        VALUES (?,?,?,?,?,?)
                    """,
                        (
                            str(uuid.uuid5(uuid.UUID(uid), fmt)),
                            uid,
                            fmt,
                            relative,
                            size,
                            digest,
                        ),
                    )
        if dst.execute("PRAGMA foreign_key_check").fetchone() or dst.execute(
            "PRAGMA integrity_check"
        ).fetchall() != [("ok",)]:
            raise ValueError("destination database failed integrity checks")
        print(
            ", ".join(
                f"{dst.execute('SELECT count(*) FROM ' + table).fetchone()[0]} {table}"
                for table in ("authors", "series", "files")
            )
        )


def migrate(source, destination, dry_run=False):
    root = source.resolve(strict=True)
    if destination.exists() or destination.is_symlink():
        raise ValueError("destination already exists, choose a new directory")
    destination = destination.resolve()
    if destination.is_relative_to(root):
        raise ValueError("destination must be outside the Calibre library")
    db = source_path(root, "metadata.db")
    with closing(sqlite3.connect(db.as_uri() + "?mode=ro", uri=True)) as src:
        src.execute("PRAGMA trusted_schema=OFF")
        src.execute("BEGIN")
        files, covers = inventory(src, root)
        if dry_run:
            build(src, files, covers, None)
            print("Dry run complete. No files written.")
            return
        with tempfile.TemporaryDirectory(
            dir=destination.parent, prefix=".calibre-"
        ) as tmp:
            output = Path(tmp) / "library"
            output.mkdir(mode=0o700)
            build(src, files, covers, output)
            output.rename(destination)
    print(f"Created {destination}")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--source", type=Path, required=True, help="directory containing metadata.db"
    )
    parser.add_argument(
        "--destination", type=Path, required=True, help="new library directory"
    )
    parser.add_argument(
        "--dry-run", action="store_true", help="validate source and schema in memory"
    )
    args = parser.parse_args()
    try:
        migrate(args.source, args.destination, args.dry_run)
    except (OSError, ValueError, sqlite3.Error, KeyError) as error:
        sys.exit(f"Import failed: {error}")

import os
import re
from collections.abc import Iterator
from dataclasses import dataclass
from datetime import UTC, datetime
from pathlib import Path
from uuid import NAMESPACE_URL, UUID, uuid5
from xml.etree import ElementTree as ET

from fastapi import Request

FEED_TYPE = "application/atom+xml;profile=opds-catalog;kind=acquisition"
MEDIA_TYPES = {".epub": "application/epub+zip", ".pdf": "application/pdf"}


@dataclass(frozen=True)
class Book:
    path: Path
    id: UUID
    media_type: str


def books(library: Path) -> Iterator[Book]:
    for root, dirs, files in os.walk(library):
        dirs[:] = [d for d in dirs if not d.startswith(".")]
        for name in files:
            path = Path(root) / name
            media_type = MEDIA_TYPES.get(path.suffix.lower())
            if (
                not media_type
                or name.startswith(".")
                or path.is_symlink()
                or not path.is_file()
            ):
                continue
            relative = path.relative_to(library).as_posix()
            yield Book(
                path, uuid5(NAMESPACE_URL, f"ebook-manager/{relative}"), media_type
            )


def timestamp(mtime: float) -> str:
    return datetime.fromtimestamp(mtime, UTC).isoformat()


def render(library: Path, request: Request) -> bytes:
    feed = ET.Element("feed", xmlns="http://www.w3.org/2005/Atom")
    url = str(request.url_for("feed"))
    ET.SubElement(feed, "id").text = url
    ET.SubElement(feed, "title").text = "Ebook library"
    ET.SubElement(ET.SubElement(feed, "author"), "name").text = "Ebook Manager"
    updated = ET.SubElement(feed, "updated")
    for rel in ("self", "start"):
        ET.SubElement(feed, "link", rel=rel, href=url, type=FEED_TYPE)

    latest = library.stat().st_mtime if library.is_dir() else 0
    for book in sorted(books(library), key=lambda b: b.path.name.casefold()):
        try:
            stat = book.path.stat()
        except FileNotFoundError:
            continue
        latest = max(latest, stat.st_mtime)
        entry = ET.SubElement(feed, "entry")
        ET.SubElement(entry, "id").text = book.id.urn
        title = re.sub(r"[\x00-\x1f\ufffe\uffff]", " ", book.path.stem)
        ET.SubElement(entry, "title").text = title
        ET.SubElement(entry, "updated").text = timestamp(stat.st_mtime)
        ET.SubElement(
            entry, "content", type="text"
        ).text = f"{title} ({book.path.suffix[1:].upper()})"
        ET.SubElement(
            entry,
            "link",
            rel="http://opds-spec.org/acquisition",
            href=str(request.url_for("download", book_id=book.id)),
            type=book.media_type,
            length=str(stat.st_size),
        )
    updated.text = timestamp(latest)
    return ET.tostring(feed, encoding="utf-8", xml_declaration=True)

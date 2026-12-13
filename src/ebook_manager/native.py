"""Inspect originals and commit immutable formats with portable metadata."""
from decimal import Decimal, InvalidOperation
import hashlib
import json
from pathlib import Path, PurePosixPath
import shutil
import tempfile
from uuid import NAMESPACE_URL, uuid5
import zipfile

from lxml import etree

from .config import ManagerError

DC = "{http://purl.org/dc/elements/1.1/}"
CONTAINER = "{urn:oasis:names:tc:opendocument:xmlns:container}"


def digest(path: Path) -> str:
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def xml(data: bytes):
    parser = etree.XMLParser(resolve_entities=False, no_network=True, load_dtd=False)
    root = etree.fromstring(data, parser)
    if root.getroottree().docinfo.doctype:
        raise ManagerError("Document types are unsupported")
    return root


def member(archive, name):
    info = archive.getinfo(name)
    if info.file_size > 4 * 1024 * 1024:
        raise ManagerError("Oversized metadata member")
    return archive.read(info)


def series_membership(name, position=None):
    name = " ".join(name.split())
    if not name:
        raise ManagerError("Series name must contain text")
    if position is not None:
        try:
            number = Decimal(position)
        except InvalidOperation as exc:
            raise ManagerError("Invalid series position") from exc
        if not number.is_finite():
            raise ManagerError("Invalid series position")
        position = str(number)
    return {"id": str(uuid5(NAMESPACE_URL, "series:" + name.casefold())),
            "name": name, "position": position}


def epub_series(metadata):
    nodes = metadata.findall("{http://www.idpf.org/2007/opf}meta")
    result = {}
    legacy = {n.get("name"): n.get("content") for n in nodes}
    for node in nodes:
        if node.get("property") != "belongs-to-collection" or not node.get("id"):
            continue
        props = {n.get("property"): (n.text or "").strip() for n in nodes
                 if n.get("refines") == "#" + node.get("id")}
        if props.get("collection-type") == "series" and (node.text or "").strip():
            name = node.text.strip()
            result[name] = props.get("group-position")
    if legacy.get("calibre:series"):
        result.setdefault(legacy["calibre:series"], legacy.get("calibre:series_index"))
    memberships = []
    for name, position in result.items():
        try:
            memberships.append(series_membership(name, position))
        except ManagerError:
            if name.strip():
                memberships.append(series_membership(name))
    return memberships


def inspect(path: Path) -> tuple[str, str, list[str], list[dict]]:
    with path.open("rb") as stream:
        magic = stream.read(8)
        if magic.startswith(b"%PDF-"):
            stream.seek(max(0, path.stat().st_size - 4096))
            if b"%%EOF" in stream.read():
                return "pdf", "", [], []
        if not magic.startswith(b"PK"):
            if path.stat().st_size <= 2 * 1024 * 1024:
                stream.seek(0)
                if xml(stream.read()).tag == "{http://ns.adobe.com/adept}fulfillmentToken":
                    return "acsm", "", [], []
            raise ManagerError("Unrecognized input")
    with zipfile.ZipFile(path) as archive:
        if member(archive, "mimetype") != b"application/epub+zip":
            raise ManagerError("Unexpected EPUB mimetype")
        container = xml(member(archive, "META-INF/container.xml"))
        entry = container.find(f".//{CONTAINER}rootfile")
        name = entry.get("full-path", "") if entry is not None else ""
        if not name or PurePosixPath(name).is_absolute() or ".." in PurePosixPath(name).parts or "\\" in name:
            raise ManagerError("Invalid EPUB package path")
        package = xml(member(archive, name))
        meta = package.find("{http://www.idpf.org/2007/opf}metadata")
        if meta is None:
            raise ManagerError("Missing EPUB metadata")
        return "epub", (meta.findtext(DC + "title") or "").strip(), [
            author.text.strip() for author in meta.findall(DC + "creator") if author.text and author.text.strip()
        ], epub_series(meta)


def commit(library, source, kind, title, authors, series, source_hash):
    checksum = digest(source)
    book_id = str(uuid5(NAMESPACE_URL, "urn:sha256:" + checksum))
    books = library / "books"
    books.mkdir(parents=True, exist_ok=True)
    destination = books / book_id
    if destination.exists():
        if digest(destination / f"book.{kind}") != checksum:
            raise ManagerError("Stored format hash mismatch")
        return book_id
    with tempfile.TemporaryDirectory(dir=library) as temp:
        staged = Path(temp) / book_id
        staged.mkdir()
        filename = f"book.{kind}"
        shutil.copyfile(source, staged / filename)
        metadata = dict(schema_version=1, id=book_id, title=title, authors=authors, series=series,
                        acquisition="unknown", source_sha256=source_hash,
                        formats=[dict(path=filename, sha256=checksum)], locked_fields=[])
        (staged / "metadata.json").write_text(json.dumps(metadata, ensure_ascii=False, indent=2) + "\n")
        staged.rename(destination)
    return book_id

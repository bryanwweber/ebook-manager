import csv
import io
import json
import os
from pathlib import Path
from tempfile import TemporaryDirectory
import xml.etree.ElementTree as ET

from .config import Config, ManagerError
from .operations import run

BOOK_FIELDS = (
    "title", "authors", "author_sort", "series", "series_index", "tags", "publisher",
    "identifiers", "cover", "comments", "formats",
)
DC = "{http://purl.org/dc/elements/1.1/}"
OPF = "{http://www.idpf.org/2007/opf}"


class Calibre:
    def __init__(self, config: Config, library: Path):
        self.config = config
        self.library = library

    def db(self, command: str, *args: str, capture: bool = False) -> str:
        if "CALIBRE_OVERRIDE_DATABASE_PATH" in os.environ:
            raise ManagerError("Unset CALIBRE_OVERRIDE_DATABASE_PATH to use the configured library")
        return run(
            [*self.config.command("calibredb"), command, "--with-library", str(self.library), *args],
            label=f"calibredb {command}",
            capture=capture,
        )

    def tool(self, name: str, *args: str, capture: bool = False) -> str:
        return run([*self.config.command(name), *args], label=name, capture=capture)

    def books(self, search: str | None = None, *, prefix: Path | None = None) -> list[dict]:
        args = ["--for-machine", "--fields", ",".join(BOOK_FIELDS), "--ascending", "--sort-by", "id"]
        if search is not None:
            args.extend(["--search", search])
        if prefix is not None:
            args.extend(["--prefix", str(prefix)])
        try:
            books = json.loads(self.db("list", *args, capture=True))
        except (ValueError, TypeError) as error:
            raise ManagerError("Calibre did not return a JSON book list") from error
        if not isinstance(books, list) or any(
            not isinstance(book, dict) or type(book.get("id")) is not int for book in books
        ):
            raise ManagerError("Calibre returned an unexpected book list")
        return books

    def inspect_file(self, path: Path, scratch_dir: Path) -> dict:
        with TemporaryDirectory(prefix="metadata-", dir=scratch_dir) as tmp:
            opf = Path(tmp) / "metadata.opf"
            self.tool("ebook-meta", str(path), "--to-opf", str(opf), capture=True)
            try:
                root = ET.parse(opf).getroot()
            except ET.ParseError as error:
                raise ManagerError(f"Invalid metadata returned for {path}") from error

        identifiers = {}
        for item in root.iter(f"{DC}identifier"):
            scheme = item.get(f"{OPF}scheme") or item.get("scheme") or ""
            value = (item.text or "").strip()
            if not scheme or scheme.lower() == "urn":
                value = value.removeprefix("urn:")
                scheme, _, value = value.partition(":")
            if scheme and value:
                identifiers[scheme.casefold()] = value
        return {
            "title": root.findtext(f".//{DC}title", ""),
            "authors": [
                item.text for item in root.iter(f"{DC}creator")
                if item.text and (item.get(f"{OPF}role") or item.get("role") or "aut") == "aut"
            ],
            "identifiers": identifiers,
        }

    def integrity_report(self) -> list[list[str]]:
        output = self.db("check_library", "--csv", capture=True)
        return list(csv.reader(io.StringIO(output)))

    def set_fields(self, book_id: int, fields: list[str], opf: Path | None = None) -> str:
        args = [str(book_id)]
        if opf is not None:
            args.append(str(opf))
        args.extend(f"--field={field}" for field in fields)
        return self.db("set_metadata", *args, capture=True)

from collections import defaultdict
import re
import unicodedata

from .calibre import Calibre
from .config import ManagerError

SCALAR_FIELDS = ("title", "author_sort", "series", "publisher")
LIST_FIELDS = ("authors", "tags")
EDITION_IDENTIFIERS = {"isbn", "asin", "amazon", "doi", "google", "kobo", "goodreads"}


def clean(value: str) -> str:
    return " ".join(unicodedata.normalize("NFC", value).split())


def key(value: str) -> str:
    return clean(value).casefold()


def authors(value: str | list[str] | None) -> list[str]:
    if isinstance(value, str):
        # Calibre doubles literal ampersands in machine output.
        parts = re.split(r"(&+)", value)
        names = [""]
        for index, part in enumerate(parts):
            if index % 2 == 0:
                names[-1] += part
            else:
                names[-1] += "&" * (len(part) // 2)
                if len(part) % 2:
                    names.append("")
        return [name.strip() for name in names if name.strip()]
    return value or []


def author_field(names: list[str]) -> str:
    return " & ".join(name.replace("&", "&&") for name in names)


def isbn_digits(value: str) -> str | None:
    digits = re.sub(r"[\s-]", "", value).upper()
    if re.fullmatch(r"[0-9]{9}[0-9X]", digits):
        checksum = sum(
            (10 - index) * (10 if digit == "X" else int(digit))
            for index, digit in enumerate(digits)
        )
        return digits if checksum % 11 == 0 else None
    if re.fullmatch(r"97[89][0-9]{10}", digits):
        checksum = sum((1, 3)[index % 2] * int(digit) for index, digit in enumerate(digits))
        return digits if checksum % 10 == 0 else None
    return None


def isbn_key(value: str) -> str | None:
    digits = isbn_digits(value)
    if digits and len(digits) == 10:
        prefix = "978" + digits[:-1]
        checksum = sum((1, 3)[index % 2] * int(digit) for index, digit in enumerate(prefix))
        return prefix + str(-checksum % 10)
    return digits


def identity_keys(book: dict):
    title = key(book.get("title") or "")
    names = tuple(sorted(key(name) for name in authors(book.get("authors"))))
    if title and names:
        yield ("title and authors", title, *names)
    for scheme, value in (book.get("identifiers") or {}).items():
        if scheme in EDITION_IDENTIFIERS and value:
            normalized = isbn_key(value) if scheme == "isbn" else value.strip().casefold()
            if normalized:
                yield ("asin" if scheme == "amazon" else scheme, normalized)


def identity_index(books: list[dict]) -> dict:
    index = defaultdict(set)
    for book in books:
        for identity in identity_keys(book):
            index[identity].add(book["id"])
    return index


def import_books(calibre: Calibre, paths, dry_run: bool, allow_duplicate: bool) -> int:
    paths = list(dict.fromkeys(paths))
    for path in paths:
        if not path.is_file() or path.is_relative_to(calibre.library):
            raise ManagerError(f"Select a regular ebook file outside the library: {path}")

    books = calibre.books()
    index = identity_index(books)
    scratch = calibre.config.scratch_dir(calibre.library)
    selected = []
    for path in paths:
        book = calibre.inspect_file(path, scratch)
        identities = list(identity_keys(book))
        matches = {match for identity in identities for match in index.get(identity, ())}
        if matches:
            print(f"{str(path)!r} matches " + ", ".join(sorted(
                f"book #{match}" if isinstance(match, int) else repr(str(match))
                for match in matches
            )), flush=True)
        if matches and not allow_duplicate:
            continue
        print(f"{'Would import' if dry_run else 'Selected'} {str(path)!r} ({book['title']!r})", flush=True)
        selected.append(path)
        for identity in identities:
            index[identity].add(path)

    if dry_run or not selected:
        return 0
    for path in selected:
        options = ["--duplicates"] if allow_duplicate else ["--automerge=disabled"]
        calibre.db("add", *options, str(path))

    added_ids = {book["id"] for book in calibre.books()} - {book["id"] for book in books}
    print(f"Added {len(added_ids)} book(s)", flush=True)
    if len(added_ids) != len(selected):
        raise ManagerError("Calibre did not add every selected file. Review the import output and audit the library.")
    return 0


def aliases_for(settings: dict) -> dict[str, dict[str, str]]:
    aliases = settings.get("aliases", {})
    fields = SCALAR_FIELDS + LIST_FIELDS
    if not isinstance(aliases, dict) or aliases.keys() - set(fields):
        raise ManagerError("metadata.aliases must contain tables for " + ", ".join(fields))
    result = {}
    for field, replacements in aliases.items():
        if not isinstance(replacements, dict):
            raise ManagerError(f"metadata.aliases.{field} must be a table")
        mapping = {}
        for original, replacement in replacements.items():
            if not isinstance(replacement, str) or not clean(replacement) or not key(original):
                raise ManagerError(f"metadata.aliases.{field} requires nonempty names")
            value = clean(replacement)
            if field == "tags" and "," in value:
                raise ManagerError("Tag aliases must map to a single tag without a comma")
            if field == "authors" and re.search(r"(?i)\s+(and|with)\s+", value):
                raise ManagerError("An author alias contains a Calibre author separator")
            if mapping.setdefault(key(original), value) != value:
                raise ManagerError(f"Conflicting aliases for {original!r} in {field}")
        for value in mapping.values():
            if mapping.get(key(value), value) != value:
                raise ManagerError(f"Use the final spelling {value!r} consistently in {field} aliases")
        result[field] = mapping
    return result


def normalization_plan(books: list[dict], aliases: dict) -> list[dict]:
    changes = []
    for book in books:
        fields = {}
        for field in SCALAR_FIELDS:
            value = book.get(field)
            if value:
                edited = aliases.get(field, {}).get(key(value), clean(value))
                if edited and edited != value:
                    fields[field] = {"from": value, "to": edited}
        for field in LIST_FIELDS:
            values = authors(book.get(field)) if field == "authors" else book.get(field) or []
            edited = []
            seen = set()
            for value in values:
                replacement = aliases.get(field, {}).get(key(value), clean(value))
                if replacement and key(replacement) not in seen:
                    seen.add(key(replacement))
                    edited.append(replacement)
            if edited and list(values) != edited:
                # Calibre's configurable parser can split names containing “and” or “with”.
                if field == "authors" and any(re.search(r"(?i)\s+(and|with)\s+", name) for name in edited):
                    continue
                fields[field] = {"from": values, "to": edited}

        if fields:
            changes.append({"id": book["id"], "title": book["title"], "fields": fields})
    return changes


def calibre_fields(changes: dict) -> list[str]:
    result = []
    for field, change in changes.items():
        value = change["to"]
        if field == "authors":
            value = author_field(value)
        elif field == "tags":
            value = ",".join(value)
        result.append(f"{field}:{value}")
    return result


def review_metadata(books: list[dict]) -> tuple[list[dict], list[dict]]:
    review = []
    for book in books:
        issues = []
        for field in ("title", "authors", "cover", "comments", "formats"):
            value = book.get(field)
            if not value or (isinstance(value, str) and key(value) in {"unknown", ""}):
                issues.append(f"missing or unknown {field}")
        isbn = (book.get("identifiers") or {}).get("isbn")
        if isbn and not isbn_digits(isbn):
            issues.append("invalid ISBN")
        if book.get("series") and book.get("series_index") is None:
            issues.append("missing series index")
        if issues:
            review.append({"id": book["id"], "title": book["title"], "issues": issues})

    duplicates = [
        {"match": list(identity), "ids": sorted(ids)}
        for identity, ids in identity_index(books).items()
        if len(ids) > 1
    ]
    return review, duplicates

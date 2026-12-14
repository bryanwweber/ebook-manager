"""Read-only OPDS 1.2 catalog over committed native books."""
import asyncio
from contextlib import asynccontextmanager, closing
from decimal import Decimal
import json
from threading import Event
from uuid import UUID, NAMESPACE_URL, uuid5

from fastapi import FastAPI, HTTPException, Query
from fastapi.responses import FileResponse, Response
from lxml import etree as xml
import sqlite3

from .config import ManagerError
from .series import series_aliases
from .worker import health, run_worker

ATOM = "http://www.w3.org/2005/Atom"
MIME = {"epub": "application/epub+zip", "pdf": "application/pdf"}
PAGE_SIZE = 50
ROOT = "/opds/index.xml"
EPOCH = "1970-01-01T00:00:00Z"


def feed_type(kind):
    return f"application/atom+xml;profile=opds-catalog;kind={kind}"


def element(parent, tag, value=None, **attrs):
    node = xml.SubElement(parent, f"{{{ATOM}}}{tag}", **attrs)
    node.text = value
    return node


def groups(book, category):
    if category == "authors":
        return [(str(uuid5(NAMESPACE_URL, "author:" + a.casefold())), a, None) for a in book["authors"]]
    return [(s["id"], s["name"], s.get("position")) for s in book.get("series", [])]


def render(title, path, kind, entries, updated, page):
    root = xml.Element(f"{{{ATOM}}}feed", nsmap={None: ATOM})
    element(root, "id", "urn:uuid:" + str(uuid5(NAMESPACE_URL, path + f"?page={page}")))
    element(root, "title", title)
    element(root, "updated", updated)
    element(element(root, "author"), "name", "Ebook Manager")
    element(root, "link", rel="start", href=ROOT, type=feed_type("navigation"))
    element(root, "link", rel="self", href=f"{path}?page={page}", type=feed_type(kind))
    offset = (page - 1) * PAGE_SIZE
    if page > 1 and offset >= len(entries):
        raise HTTPException(404)
    if offset + PAGE_SIZE < len(entries):
        element(root, "link", rel="next", href=f"{path}?page={page + 1}", type=feed_type(kind))
    for item in entries[offset:offset + PAGE_SIZE]:
        entry = element(root, "entry")
        element(entry, "title", item["title"])
        element(entry, "id", "urn:uuid:" + item["id"])
        element(entry, "updated", item.get("updated", updated))
        element(entry, "content", item["title"], type="text")
        if "href" in item:
            element(entry, "link", rel="subsection", href=item["href"], type=feed_type(item["kind"]))
        else:
            for name in item["authors"]:
                element(element(entry, "author"), "name", name)
            for fmt in item["formats"]:
                filename = fmt["path"]
                extension = filename.split(".")[-1]
                if extension in MIME and filename == f"book.{extension}":
                    element(entry, "link", rel="http://opds-spec.org/acquisition",
                            type=MIME[extension], href=f"/books/{item['id']}/{filename}")
    return Response(xml.tostring(root, encoding="utf-8", xml_declaration=True), media_type=feed_type(kind))


def navigation(title, href, kind):
    return {"id": str(uuid5(NAMESPACE_URL, href)), "title": title, "href": href, "kind": kind}


def application(config):
    cfg = config.table("intake")
    library = config.resolve_path(cfg["library"])
    books = library / "books"
    ledger = config.resolve_path(cfg["state"]) / "jobs.sqlite"
    @asynccontextmanager
    async def lifespan(app):
        stopping = Event()
        task = asyncio.create_task(asyncio.to_thread(run_worker, config, stopping))
        app.state.intake = task
        try:
            yield
        finally:
            stopping.set()
            await task

    app = FastAPI(lifespan=lifespan, docs_url=None, redoc_url=None, openapi_url=None)

    def records(book_id=None):
        if not ledger.is_file():
            raise HTTPException(503, "Intake is initializing")
        query = "SELECT book_id, min(created), max(updated) FROM jobs WHERE state='committed'"
        values = ()
        if book_id is not None:
            query += " AND book_id=?"
            values = (str(book_id),)
        with closing(sqlite3.connect(ledger.as_uri() + "?mode=ro", uri=True)) as db:
            try:
                return db.execute(query + " GROUP BY book_id ORDER BY book_id", values).fetchall()
            except sqlite3.OperationalError as error:
                raise HTTPException(503, "Catalog unavailable") from error

    def catalog():
        result = []
        aliases = series_aliases(library)
        for book_id, added, updated in records():
            sidecar = books / str(UUID(book_id)) / "metadata.json"
            book = json.loads(sidecar.read_text())
            book.update(id=book_id, added=added, updated=updated.replace(" ", "T") + "Z")
            for membership in book.get("series", []):
                if alias := aliases.get(membership["id"]):
                    membership.update(id=alias["id"], name=alias["name"])
                    book["updated"] = max(book["updated"], alias["updated"])
            result.append(book)
        return result

    @app.get("/health")
    def readiness():
        if app.state.intake.done():
            raise HTTPException(503, "Intake stopped")
        try:
            health(config)
        except (ManagerError, OSError, sqlite3.Error) as error:
            raise HTTPException(503, "Worker storage unavailable") from error
        return {"status": "ok"}

    sections = {"recent": "Recently added", "titles": "All titles", "authors": "By author", "series": "By series"}

    @app.get(ROOT)
    def index():
        items = [navigation(label, f"/opds/{key}", "navigation" if key in {"authors","series"} else "acquisition")
                 for key, label in sections.items()]
        latest = max((r[2] for r in records()), default="1970-01-01 00:00:00")
        return render("Ebook Manager", ROOT, "navigation", items, latest.replace(" ", "T") + "Z", 1)

    @app.get("/opds/{section}")
    def browse(section: str, page: int = Query(1, ge=1)):
        if section not in sections:
            raise HTTPException(404)
        items = catalog()
        updated = max((b["updated"] for b in items), default=EPOCH)
        path = f"/opds/{section}"
        kind = "acquisition"
        if section in {"authors", "series"}:
            kind = "navigation"
            names = {key: name for book in items for key, name, _ in groups(book, section)}
            items = [navigation(name, f"{path}/{key}", "acquisition") for key, name in names.items()]
        items.sort(key=lambda item: (item["title"].casefold(), item["id"]))
        if section == "recent":
            items.sort(key=lambda item: item["added"], reverse=True)
        return render(sections[section], path, kind, items, updated, page)

    @app.get("/opds/{section}/{group_id}")
    def group(section: str, group_id: UUID, page: int = Query(1, ge=1)):
        if section not in {"authors", "series"}:
            raise HTTPException(404)
        members = []
        for book in catalog():
            for key, name, position in groups(book, section):
                if key == str(group_id):
                    members.append((Decimal(position) if position else Decimal("Infinity"), book, name))
                    break
        if not members:
            raise HTTPException(404)
        members.sort(key=lambda item: (item[0], item[1]["title"].casefold(), item[1]["id"]))
        items = [dict(book, title=f"{pos} · {book['title']}") if pos.is_finite() else book
                 for pos, book, _ in members]
        return render(members[0][2], f"/opds/{section}/{group_id}", "acquisition", items,
                      max(b["updated"] for b in items), page)

    @app.get("/books/{book_id}/{filename}")
    def download(book_id: UUID, filename: str):
        ext = filename.rsplit(".", 1)[-1]
        if ext not in MIME or filename != "book." + ext or not records(book_id):
            raise HTTPException(404)
        folder = books / str(book_id)
        target = folder / filename
        if folder.is_symlink() or target.is_symlink() or not target.is_file():
            raise HTTPException(404)
        return FileResponse(target, media_type=MIME[ext], filename=filename)

    return app

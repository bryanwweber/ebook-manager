"""Single-writer Syncthing reconciliation and durable intake receipts."""
from contextlib import closing
import hashlib
import json
import os
import stat
from pathlib import Path
import sqlite3
import subprocess
import tempfile
import zipfile

from lxml import etree

from .config import ManagerError
from .fulfillment import fulfill
from .native import commit, digest, inspect, series_membership
from .operations import library_lock
from .series import rename_series

SCHEMA = """CREATE TABLE IF NOT EXISTS jobs (
    id TEXT PRIMARY KEY, state TEXT NOT NULL, attempts INTEGER NOT NULL DEFAULT 0,
    created TEXT DEFAULT CURRENT_TIMESTAMP, updated TEXT DEFAULT CURRENT_TIMESTAMP,
    book_id TEXT, error TEXT)"""


def set_state(db, job, state, error=None, book_id=None):
    with db:
        db.execute("UPDATE jobs SET state=?, error=?, book_id=coalesce(?, book_id), "
                   "updated=CURRENT_TIMESTAMP WHERE id=?", (state, error, book_id, job))


def receive(db, inbox, state, stopping):
    for path in sorted(inbox.iterdir()):
        if stopping():
            break
        if (path.name.startswith((".", "~")) or ".sync-conflict-" in path.name.lower()
                or path.suffix.lower() not in {".acsm", ".epub", ".pdf"}
                or path.is_symlink() or not path.is_file()):
            continue
        # Syncthing renames completed transfers into place. Also detect local edits
        # during copying. Keep the phone's copy intact on bidirectional folders.
        before = path.stat(follow_symlinks=False)
        signature = (path.name, before.st_dev, before.st_ino, before.st_size, before.st_ctime_ns)
        if db.execute("SELECT 1 FROM seen WHERE name=? AND device=? AND inode=? AND size=? AND ctime=?",
                      signature).fetchone():
            continue
        with tempfile.TemporaryDirectory(dir=state) as temp:
            staged = Path(temp) / "source"
            with os.fdopen(os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK), "rb") as incoming, staged.open("wb") as output:
                if not stat.S_ISREG(os.fstat(incoming.fileno()).st_mode):
                    continue
                checksum = hashlib.sha256()
                while block := incoming.read(1024 * 1024):
                    output.write(block)
                    checksum.update(block)
            after = path.stat()
            if (before.st_ino, before.st_ctime_ns) != (after.st_ino, after.st_ctime_ns):
                continue
            job = checksum.hexdigest()
            folder = state / job
            folder.mkdir(exist_ok=True)
            if not (folder / "source").exists():
                staged.rename(folder / "source")
            with db:
                db.execute("INSERT OR IGNORE INTO jobs(id,state) VALUES (?, 'staged')", (job,))
                db.execute("INSERT OR REPLACE INTO seen VALUES (?,?,?,?,?)", signature)


def process(db, row, state, library, config):
    job = row["id"]
    folder = state / job
    source = folder / "source"
    try:
        kind, title, authors, series = inspect(source)
        if kind == "acsm":
            attempt = folder / f"attempt-{row['attempts']}"
            ready = attempt / "ready"
            if not ready.exists():
                if row["state"] == "fulfilling":
                    raise ManagerError("Uncertain fulfillment outcome; review before retry")
                if row["attempts"] >= 3:
                    raise ManagerError("Fulfillment attempt limit reached")
                cfg = config.table("intake")
                release = config.resolve_path(cfg.get("release"))
                activation = config.resolve_path(cfg.get("activation"))
                attempt = folder / f"attempt-{row['attempts'] + 1}"
                attempt.mkdir(exist_ok=True)
                with db:
                    db.execute("UPDATE jobs SET state='fulfilling', attempts=attempts+1, "
                               "updated=CURRENT_TIMESTAMP WHERE id=?", (job,))
                ready = fulfill(source, attempt, release, activation)
            outputs = list(ready.iterdir())
            if len(outputs) != 1 or outputs[0].is_symlink() or not outputs[0].is_file():
                raise ManagerError("Invalid fulfillment output")
            source = outputs[0]
            kind, title, authors, series = inspect(source)
            if kind not in {"pdf", "epub"}:
                raise ManagerError("Fulfillment produced an unsupported format")
            set_state(db, job, "fulfilled")
        book = commit(library, source, kind, title, authors, series, job)
        metadata = json.loads((library / "books" / book / "metadata.json").read_text())
        needs_review = not metadata["title"] or not metadata["authors"]
        if not needs_review:
            identity = (metadata["title"].casefold(), sorted(a.casefold() for a in metadata["authors"]))
            for sidecar in (library / "books").glob("*/metadata.json"):
                if sidecar.parent.name != book:
                    other = json.loads(sidecar.read_text())
                    if (other["title"].casefold(), sorted(a.casefold() for a in other["authors"])) == identity:
                        needs_review = True
                        break
        set_state(db, job, "review-required" if needs_review else "committed", book_id=book)
    except (ValueError, OSError, KeyError, etree.XMLSyntaxError, zipfile.BadZipFile,
            subprocess.SubprocessError, ManagerError) as exc:
        reason = str(exc) if isinstance(exc, ManagerError) else type(exc).__name__
        set_state(db, job, "failed", reason)


def run_intake(config, args, stopping=lambda: False):
    cfg = config.table("intake")
    inbox, state, library = [config.resolve_path(cfg.get(key)) for key in ("inbox", "state", "library")]
    paths = [inbox, state, library]
    for key in ("activation", "release"):
        if key in cfg:
            paths.append(config.resolve_path(cfg[key]))
    legacy = config.table("library").get("path")
    if legacy:
        paths.append(config.resolve_path(legacy))
    for i, path in enumerate(paths):
        if any(path.is_relative_to(other) or other.is_relative_to(path) for other in paths[:i]):
            raise ManagerError("Intake, activation, release and legacy library paths must be separate")
    if (library / "metadata.db").exists():
        raise ManagerError("Choose a native library separate from Calibre")
    for directory in (state, library):
        directory.mkdir(mode=0o700, parents=True, exist_ok=True)
    if state.stat().st_mode & 0o077:
        raise ManagerError("Intake state directory must be private (0700)")
    with library_lock(state), library_lock(library), closing(sqlite3.connect(state / "jobs.sqlite")) as db:
        db.row_factory = sqlite3.Row
        db.execute(SCHEMA)
        db.execute("CREATE TABLE IF NOT EXISTS seen (name TEXT PRIMARY KEY, device INTEGER, "
                   "inode INTEGER, size INTEGER, ctime INTEGER)")
        # A staged source can survive a crash between rename and ledger insert.
        with db:
            for folder in state.iterdir():
                if (len(folder.name) == 64 and all(c in "0123456789abcdef" for c in folder.name)
                        and (folder / "source").is_file()):
                    db.execute("INSERT OR IGNORE INTO jobs(id,state) VALUES (?, 'staged')", (folder.name,))
        if args.command == "series":
            series_id = rename_series(library, args.old_name, args.new_name)
            print(json.dumps({"series_id": series_id}))
            return 0
        if args.command == "review":
            pending = db.execute("SELECT id,book_id FROM jobs WHERE state='review-required'").fetchall()
            if args.action == "list":
                print(json.dumps([dict(row) for row in pending]))
                return 0
            match = db.execute("SELECT book_id FROM jobs WHERE id=? AND state IN ('review-required', 'committed')", (args.id,)).fetchone()
            if match is None:
                raise ManagerError("Expected a committed book or a job awaiting review")
            sidecar = library / "books" / match["book_id"] / "metadata.json"
            metadata = json.loads(sidecar.read_text())
            if args.series is not None:
                metadata["series"] = [series_membership(*item) for item in args.series]
                metadata["locked_fields"] = sorted(set(metadata["locked_fields"]) | {"series"})
            if args.title:
                metadata["title"] = args.title.strip()
            if args.author:
                metadata["authors"] = [name.strip() for name in args.author]
            if not metadata["title"] or not metadata["authors"] or not all(metadata["authors"]):
                raise ManagerError("Provide a title and at least one author for this record")
            metadata["locked_fields"] = sorted(set(metadata["locked_fields"]) | {"title", "authors"})
            with tempfile.NamedTemporaryFile("w", dir=sidecar.parent, delete=False) as edited:
                json.dump(metadata, edited, ensure_ascii=False, indent=2)
            Path(edited.name).replace(sidecar)
            set_state(db, args.id, "committed")
            print(json.dumps({"book_id": match["book_id"], "state": "committed"}))
            return 0
        if args.command == "jobs":
            if args.action == "list":
                print(json.dumps([dict(row) for row in db.execute("SELECT * FROM jobs ORDER BY created,id")]))
                return 0
            with db:
                changed = db.execute("UPDATE jobs SET state='staged',error=NULL, updated=CURRENT_TIMESTAMP "
                                     "WHERE id=? AND state='failed' AND attempts<3", (args.id,))
            if not changed.rowcount:
                raise ManagerError("Expected a failed job below the attempt limit")
        else:
            receive(db, inbox, state, stopping)
        selection = "SELECT * FROM jobs WHERE state IN ('staged','fulfilling','fulfilled')"
        rows = db.execute(selection + (" AND id=?" if args.command == "jobs" else ""),
                          (args.id,) if args.command == "jobs" else ()).fetchall()
        for row in rows:
            if stopping():
                break
            process(db, row, state, library, config)
        counts = dict(db.execute("SELECT state,count(*) FROM jobs GROUP BY state"))
        print(json.dumps(counts))
        return int(bool(counts.get("failed")))

"""Single-writer Syncthing reconciliation and durable intake receipts."""
from contextlib import closing
import hashlib
import json
from pathlib import Path
import sqlite3
import subprocess
import tempfile
import zipfile

from lxml import etree

from .config import ManagerError
from .fulfillment import fulfill
from .native import commit, digest, inspect
from .operations import library_lock

SCHEMA = """CREATE TABLE IF NOT EXISTS jobs (
    id TEXT PRIMARY KEY, state TEXT NOT NULL, attempts INTEGER NOT NULL DEFAULT 0,
    created TEXT DEFAULT CURRENT_TIMESTAMP, updated TEXT DEFAULT CURRENT_TIMESTAMP,
    book_id TEXT, error TEXT)"""


def set_state(db, job, state, error=None, book_id=None):
    with db:
        db.execute("UPDATE jobs SET state=?, error=?, book_id=coalesce(?, book_id), "
                   "updated=CURRENT_TIMESTAMP WHERE id=?", (state, error, book_id, job))


def receive(db, inbox, state):
    for path in sorted(inbox.iterdir()):
        if (path.name.startswith((".", "~")) or ".sync-conflict-" in path.name.lower()
                or path.suffix.lower() not in {".acsm", ".epub", ".pdf"}
                or path.is_symlink() or not path.is_file()):
            continue
        # Syncthing renames completed transfers into place. Also detect local edits
        # during copying. Keep the phone's copy intact on bidirectional folders.
        with tempfile.TemporaryDirectory(dir=state) as temp:
            staged = Path(temp) / "source"
            before = path.stat()
            with path.open("rb") as incoming, staged.open("wb") as output:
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


def process(db, row, state, library, config):
    job = row["id"]
    folder = state / job
    source = folder / "source"
    try:
        kind, title, authors = inspect(source)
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
            kind, title, authors = inspect(source)
            if kind not in {"pdf", "epub"}:
                raise ManagerError("Fulfillment produced an unsupported format")
            set_state(db, job, "fulfilled")
        book = commit(library, source, kind, title, authors, job)
        set_state(db, job, "committed" if title and authors else "review-required", book_id=book)
    except (ValueError, OSError, KeyError, etree.XMLSyntaxError, zipfile.BadZipFile,
            subprocess.SubprocessError, ManagerError) as exc:
        reason = str(exc) if isinstance(exc, ManagerError) else type(exc).__name__
        set_state(db, job, "failed", reason)


def run_intake(config, args):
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
            receive(db, inbox, state)
        selection = "SELECT * FROM jobs WHERE state IN ('staged','fulfilling','fulfilled')"
        rows = db.execute(selection + (" AND id=?" if args.command == "jobs" else ""),
                          (args.id,) if args.command == "jobs" else ()).fetchall()
        for row in rows:
            process(db, row, state, library, config)
        counts = dict(db.execute("SELECT state,count(*) FROM jobs GROUP BY state"))
        print(json.dumps(counts))
        return int(bool(counts.get("failed")))

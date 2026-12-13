from contextlib import ExitStack, closing, contextmanager
import logging
import os
from pathlib import Path
import shutil
import sqlite3
import stat
from tempfile import TemporaryDirectory

from .config import ManagerError

LOG = logging.getLogger(__name__)
DATABASES = (Path("metadata.db"), Path("full-text-search.db"), Path(".calnotes/notes.db"))
SIDECARS = {
    path.with_name(path.name + suffix)
    for path in DATABASES
    for suffix in ("-wal", "-shm", "-journal")
}


def walk_error(error: OSError) -> None:
    raise error


def manifest(library: Path) -> dict[Path, tuple[int, ...]]:
    entries = {}
    for root, dirs, files in os.walk(library, onerror=walk_error):
        for name in dirs + files:
            path = Path(root, name)
            relative = path.relative_to(library)
            info = path.lstat()
            if relative in SIDECARS:
                if not stat.S_ISREG(info.st_mode):
                    raise ManagerError(f"A Calibre database sidecar is not a regular file: {path}")
                continue

            identity = (info.st_mode, info.st_dev, info.st_ino)
            if stat.S_ISDIR(info.st_mode):
                entries[relative] = identity
            elif stat.S_ISREG(info.st_mode):
                entries[relative] = (*identity, info.st_size, info.st_mtime_ns, info.st_ctime_ns)
            else:
                raise ManagerError(f"Cannot snapshot a symlink or special file: {path}")
    return entries


def connect(path: Path, mode: str) -> sqlite3.Connection:
    return sqlite3.connect(f"{path.as_uri()}?mode={mode}", uri=True, timeout=5)


def copy_database(source: Path, destination: Path) -> None:
    # The separate reader includes committed WAL pages in the standalone copy.
    with closing(connect(source, "ro")) as reader, closing(connect(destination, "rwc")) as writer:
        reader.backup(writer)
        writer.execute("PRAGMA journal_mode=DELETE").fetchone()


def finalize_snapshot(snapshot: Path) -> None:
    """Consolidate SQLite sidecars that Calibre may have created during validation."""
    try:
        for path in DATABASES:
            database = snapshot / path
            if database.is_file():
                with closing(connect(database, "rw")) as connection:
                    mode, = connection.execute("PRAGMA journal_mode=DELETE").fetchone()
                    if mode != "delete":
                        raise ManagerError(f"Could not consolidate temporary database {path}")
    except sqlite3.Error as error:
        raise ManagerError(f"Could not finalize the Calibre snapshot: {error}") from error
    if any((snapshot / path).exists() for path in SIDECARS):
        raise ManagerError("Calibre database sidecars remain in the temporary snapshot")


@contextmanager
def library_snapshot(library: Path, scratch_dir: Path):
    """Stage the catalog and files while preventing SQLite writes to the source."""
    LOG.info("Staging a library snapshot")
    with TemporaryDirectory(prefix="library-", dir=scratch_dir) as temporary:
        snapshot = Path(temporary)
        before = manifest(library)
        if Path("metadata.db") not in before:
            raise ManagerError(f"Calibre metadata.db disappeared from {library}")

        try:
            with ExitStack() as locks:
                for path in DATABASES:
                    if path in before:
                        connection = locks.enter_context(closing(connect(library / path, "rw")))
                        connection.execute("BEGIN IMMEDIATE")

                for relative, info in before.items():
                    source = library / relative
                    destination = snapshot / relative
                    if stat.S_ISDIR(info[0]):
                        destination.mkdir(exist_ok=True)
                    elif relative in DATABASES:
                        copy_database(source, destination)
                    else:
                        shutil.copy2(source, destination, follow_symlinks=False)

                if manifest(library) != before:
                    raise ManagerError("The Calibre library changed during staging. Close other writers and retry.")
        except sqlite3.Error as error:
            raise ManagerError(f"Could not snapshot the Calibre databases: {error}") from error

        yield snapshot

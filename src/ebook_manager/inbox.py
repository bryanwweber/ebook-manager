import hashlib
import logging
import subprocess
import sys
from pathlib import Path
from tempfile import TemporaryDirectory
from threading import Event

from .opds import MEDIA_TYPES

logger = logging.getLogger(__name__)
ACTIVATION_FILES = ("activation.xml", "device.xml", "devicesalt")


def fingerprint(path: Path) -> tuple[int, int, int]:
    stat = path.stat()
    return stat.st_ino, stat.st_size, stat.st_mtime_ns


class Inbox:
    def __init__(self, folder: Path, library: Path, plugin: Path, activation: Path):
        self.folder = folder
        self.library = library
        self.plugin = plugin
        self.activation = activation
        self.pending: dict[Path, tuple[int, int, int]] = {}
        self.processed: dict[Path, tuple[int, int, int]] = {}

    def watch(self, stop: Event, interval: float) -> None:
        while not stop.is_set():
            try:
                self.scan(stop)
            except OSError:
                logger.exception("Cannot scan the inbox")
            stop.wait(interval)

    def scan(self, stop: Event) -> None:
        tickets = {
            path
            for path in self.folder.iterdir()
            if not path.name.startswith(".")
            and path.suffix.lower() in {".acsm", ".ascm"}
            and not path.is_symlink()
            and path.is_file()
        }
        for cache in (self.pending, self.processed):
            for removed in cache.keys() - tickets:
                del cache[removed]

        for path in sorted(tickets):
            if stop.is_set():
                return
            try:
                stamp = fingerprint(path)
                if self.processed.get(path) == stamp:
                    continue
                # Let a copy or sync finish before submitting its contents.
                if self.pending.get(path) != stamp:
                    self.pending[path] = stamp
                    continue
                ticket = path.read_bytes()
                if fingerprint(path) != stamp:
                    continue
                self.processed[path] = stamp
                self.fulfill(ticket)
            except (OSError, ValueError, subprocess.SubprocessError) as error:
                # The plugin prints the license response and signed URLs. Keep
                # them out of service logs, including when fulfillment fails.
                logger.error("Could not import %r: %s", path.name, error)

    def fulfill(self, ticket: bytes) -> None:
        destination = self.library / hashlib.sha256(ticket).hexdigest()
        if destination.is_dir():
            return
        if not (self.plugin / "fulfill.py").is_file():
            raise ValueError("ACSM Input is missing. Check EBOOK_PLUGIN")
        if not all((self.activation / name).is_file() for name in ACTIVATION_FILES):
            raise ValueError("Activation is incomplete. Check EBOOK_ACTIVATION")

        with TemporaryDirectory(dir=self.library, prefix=".fulfill-") as work:
            source = Path(work) / "request.acsm"
            source.write_bytes(ticket)
            output = Path(work) / "book"
            output.mkdir()
            subprocess.run(
                [
                    sys.executable,
                    "-I",
                    "-B",
                    Path(__file__).with_name("plugin.py"),
                    self.plugin,
                    self.activation,
                    source,
                ],
                cwd=output,
                stdin=subprocess.DEVNULL,
                stdout=subprocess.DEVNULL,
                stderr=subprocess.DEVNULL,
                check=True,
                timeout=180,
            )
            files = list(output.iterdir())
            if (
                len(files) != 1
                or files[0].suffix.lower() not in MEDIA_TYPES
                or files[0].is_symlink()
                or not files[0].is_file()
                or not files[0].stat().st_size
            ):
                raise ValueError("Expected one fulfilled EPUB or PDF")
            # Publish only the book. Its directory doubles as a persistent
            # receipt, including when a ticket reappears under another name.
            output.rename(destination)
            logger.info("Imported %r", files[0].name)

from contextlib import redirect_stdout
import io
import json
from pathlib import Path
import sqlite3
import tempfile
import unittest
from unittest.mock import patch
import zipfile

from ebook_manager.cli import build_parser
from ebook_manager.config import Config, ManagerError
from ebook_manager.inbox import run_intake


def epub(path):
    with zipfile.ZipFile(path, "w") as archive:
        archive.writestr("mimetype", "application/epub+zip")
        archive.writestr("META-INF/container.xml", """<container xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
            <rootfiles><rootfile full-path="deep/package.opf"/></rootfiles></container>""")
        archive.writestr("deep/package.opf", """<package xmlns="http://www.idpf.org/2007/opf">
            <metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>A &amp; B</dc:title>
            <dc:creator>Example Author</dc:creator></metadata></package>""")


class Intake(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.inbox = self.root / "inbox"
        self.inbox.mkdir()
        config = self.root / "config.toml"
        config.write_text('[intake]\ninbox="inbox"\nstate="state"\nlibrary="native"\n'
                          'release="release.zip"\nactivation="activation"\n')
        self.config = Config(config)

    def invoke(self, *args):
        with redirect_stdout(io.StringIO()) as output:
            status = run_intake(self.config, build_parser().parse_args(args))
        return status, json.loads(output.getvalue())

    def test_epub_content_routing_and_repeat(self):
        source = self.inbox / "example.pdf"
        epub(source)
        (self.inbox / ".stfolder").mkdir()
        (self.inbox / "other.sync-conflict-001.epub").touch()
        (self.inbox / ".syncthing.book.epub.tmp").touch()
        for _ in range(2):
            self.assertEqual(self.invoke("import-inbox"), (0, {"committed": 1}))
        book, = (self.root / "native/books").iterdir()
        self.assertEqual((book / "book.epub").read_bytes(), source.read_bytes())
        metadata = json.loads((book / "metadata.json").read_text())
        self.assertEqual(metadata["acquisition"], "unknown")
        self.assertEqual(metadata["title"], "A & B")

    def test_ambiguous_fulfillment_requires_explicit_retry(self):
        (self.inbox / "loan.acsm").write_text('<fulfillmentToken xmlns="http://ns.adobe.com/adept"/>')
        with patch("ebook_manager.inbox.fulfill", side_effect=ManagerError("Uncertain outcome")) as adapter:
            for _ in range(2):
                self.assertEqual(self.invoke("import-inbox"), (1, {"failed": 1}))
            adapter.assert_called_once()
        _, jobs = self.invoke("jobs", "list")
        self.assertEqual(jobs[0]["attempts"], 1)
        def success(source, attempt, release, activation):
            ready = attempt / "ready"
            ready.mkdir()
            epub(ready / "result.epub")
            return ready
        with patch("ebook_manager.inbox.fulfill", side_effect=success) as adapter:
            self.assertEqual(self.invoke("jobs", "retry", jobs[0]["id"]), (0, {"committed": 1}))
            # Crash after the external call or the atomic book rename, before receipt.
            with sqlite3.connect(self.root / "state/jobs.sqlite") as db:
                db.execute("UPDATE jobs SET state='fulfilling'")
            self.assertEqual(self.invoke("import-inbox"), (0, {"committed": 1}))
            adapter.assert_called_once()

    def test_malformed_input_does_not_block_other_jobs(self):
        (self.inbox / "bad.acsm").write_bytes(b'<!DOCTYPE a><a/>')
        (self.inbox / "document.pdf").write_bytes(b"%PDF-1.4\n%%EOF\n")
        self.assertEqual(self.invoke("import-inbox"), (1, {"failed": 1, "review-required": 1}))

    def test_review_preserves_original(self):
        source = self.inbox / "book.pdf"
        source.write_bytes(b"%PDF-1.7\n%%EOF\n")
        self.invoke("import-inbox")
        _, pending = self.invoke("review", "list")
        job = pending[0]
        self.invoke("review", "apply", job["id"], "--title", "Reviewed", "--author", "Author")
        folder = self.root / "native/books" / job["book_id"]
        self.assertEqual((folder / "book.pdf").read_bytes(), source.read_bytes())
        self.assertEqual(json.loads((folder / "metadata.json").read_text())["locked_fields"], ["authors", "title"])
        self.assertEqual(self.invoke("review", "list"), (0, []))

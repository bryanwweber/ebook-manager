from contextlib import contextmanager
from pathlib import Path
import socket
import subprocess
import sys
import tempfile
import time
import unittest
from urllib.error import HTTPError, URLError
from urllib.request import urlopen
from xml.etree import ElementTree as ET
import zipfile

from ebook_manager.cli import build_parser
from ebook_manager.config import Config
from ebook_manager.inbox import run_intake

NS = "{http://www.w3.org/2005/Atom}"


@contextmanager
def server(config):
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
        sock.listen()
        script = """import sys, uvicorn
from pathlib import Path
from ebook_manager.opds import application
from ebook_manager.config import Config
uvicorn.run(application(Config(Path(sys.argv[1]))), fd=int(sys.argv[2]), log_level="error")
"""
        process = subprocess.Popen([sys.executable, "-c", script, str(config), str(sock.fileno())],
                                   pass_fds=(sock.fileno(),))
        base = f"http://127.0.0.1:{port}"
        try:
            for _ in range(100):
                if process.poll() is not None:
                    raise RuntimeError("OPDS server exited")
                try:
                    with urlopen(base + "/health", timeout=.2):
                        break
                except (URLError, TimeoutError):
                    time.sleep(.05)
            else:
                raise RuntimeError("OPDS server startup timed out")
            yield base
        finally:
            process.terminate()
            process.wait(timeout=10)


class Catalog(unittest.TestCase):
    def test_browse_series_download_and_review(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            inbox = root / "inbox"
            inbox.mkdir()
            config = root / "config.toml"
            config.write_text('[intake]\ninbox="inbox"\nlibrary="library"\nstate="state"\n')
            for title, index in [("Last", "2"), ("First", "1.5")]:
                with zipfile.ZipFile(inbox / f"{title}.epub", "w") as z:
                    z.writestr("mimetype", "application/epub+zip")
                    z.writestr("META-INF/container.xml", '<container xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfile full-path="book.opf"/></container>')
                    z.writestr("book.opf", f'''<package xmlns="http://www.idpf.org/2007/opf"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
                        <dc:title>{title}</dc:title><dc:creator>Writer</dc:creator>
                        <meta property="belongs-to-collection" id="s">A &amp; B</meta>
                        <meta refines="#s" property="collection-type">series</meta>
                        <meta refines="#s" property="group-position">{index}</meta>
                        </metadata></package>''')
            (inbox / "review.pdf").write_bytes(b"%PDF-1.4\n%%EOF")
            with server(config) as base:
                def feed(path):
                    with urlopen(base + path) as response:
                        self.assertIn("opds-catalog", response.headers["Content-Type"])
                        return ET.fromstring(response.read())
                sections = feed("/opds/index.xml").findall(NS + "entry")
                self.assertEqual(len(sections), 4)
                series, = feed("/opds/series").findall(NS + "entry")
                link = series.find(NS + "link").get("href")
                entries = feed(link).findall(NS + "entry")
                self.assertEqual([e.findtext(NS + "title") for e in entries], ["1.5 · First", "2 · Last"])
                download = entries[0].find(NS + "link").get("href")
                with urlopen(base + download) as response:
                    self.assertEqual(response.read(), (inbox / "First.epub").read_bytes())
                import hashlib
                job = hashlib.sha256((inbox / "First.epub").read_bytes()).hexdigest()
                run_intake(Config(config), build_parser().parse_args(["review", "apply", job, "--title", "Revised"]))
                revised = feed(link).find(NS + "entry")
                self.assertEqual(revised.findtext(NS + "title"), "1.5 · Revised")
                self.assertEqual(revised.find(NS + "link").get("href"), download)
                rename = build_parser().parse_args(["series", "rename", "A & B", "Renamed series"])
                run_intake(Config(config), rename)
                renamed, = feed("/opds/series").findall(NS + "entry")
                self.assertEqual(renamed.findtext(NS + "title"), "Renamed series")
                self.assertEqual(renamed.find(NS + "link").get("href"), link)
                self.assertEqual(feed(link).findtext(NS + "title"), "Renamed series")
                edit = build_parser().parse_args(
                    ["review", "apply", job, "--series", "Renamed series", "1.5"]
                )
                run_intake(Config(config), edit)
                self.assertEqual(len(feed(link).findall(NS + "entry")), 2)
                pending = next(p.parent.name for p in (root / "library/books").glob("*/book.pdf"))
                for private in [f"/books/{pending}/book.pdf", download.replace("book.epub", "metadata.json")]:
                    with self.assertRaises(HTTPError) as error:
                        urlopen(base + private)
                    self.assertEqual(error.exception.code, 404)

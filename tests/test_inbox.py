import time
from pathlib import Path
from threading import Event
from xml.etree import ElementTree as ET

import pytest
from fastapi.testclient import TestClient

from ebook_manager.app import create_app
from ebook_manager.inbox import ACTIVATION_FILES, Inbox


@pytest.fixture
def inbox(tmp_path: Path) -> Inbox:
    folder = tmp_path / "inbox"
    library = tmp_path / "library"
    activation = tmp_path / "activation"
    plugin = tmp_path / "plugin"
    for directory in (folder, library, activation, plugin / "acsm_input"):
        directory.mkdir(parents=True)
    for name in ACTIVATION_FILES:
        (activation / name).touch()

    # Run the real adapter in its subprocess with an offline plugin stand-in.
    (plugin / "acsm_input" / "libadobe.py").write_text("""
from pathlib import Path

def update_account_path(folder):
    assert (Path(folder) / 'activation.xml').exists()
""")
    (plugin / "fulfill.py").write_text("""
from pathlib import Path

def fulfill(ticket):
    data = Path(ticket).read_bytes()
    with Path(__file__).with_name("calls").open("ab") as log:
        log.write(data + b"\\n")
    return data != b"reject", data

def download(data):
    print("private license")
    Path("A book.epub").write_bytes(data)
    return data != b"failed download"
""")
    return Inbox(folder, library, plugin, activation)


def test_stable_files_and_duplicates(inbox: Inbox):
    stop = Event()
    ticket = inbox.folder / "Book.ACSM"
    ticket.write_bytes(b"partial")
    (inbox.folder / ".sync.acsm").write_bytes(b"ignored")
    (inbox.folder / "link.acsm").symlink_to(ticket)
    (inbox.folder / "other.txt").touch()
    inbox.scan(stop)
    ticket.write_bytes(b"first")
    inbox.scan(stop)
    assert not list(inbox.library.iterdir())
    inbox.scan(stop)
    inbox.scan(stop)
    ticket.rename(inbox.folder / "copy.ascm")
    ticket.write_bytes(b"second")
    inbox.scan(stop)
    inbox.scan(stop)

    restarted = Inbox(inbox.folder, inbox.library, inbox.plugin, inbox.activation)
    restarted.scan(stop)
    restarted.scan(stop)
    assert (inbox.plugin / "calls").read_bytes() == b"first\nsecond\n"
    assert {book.read_bytes() for book in inbox.library.glob("*/A book.epub")} == {
        b"first",
        b"second",
    }


def test_failed_tickets_are_private_and_do_not_block_others(
    inbox: Inbox, caplog: pytest.LogCaptureFixture
):
    for name, data in [("a", b"reject"), ("b", b"failed download"), ("c", b"success")]:
        (inbox.folder / f"{name}.acsm").write_bytes(data)
    for _ in range(3):
        inbox.scan(Event())
    assert (
        inbox.plugin / "calls"
    ).read_bytes() == b"reject\nfailed download\nsuccess\n"
    assert [p.read_bytes() for p in inbox.library.rglob("*") if p.is_file()] == [
        b"success"
    ]
    assert caplog.text.count("Could not import") == 2
    assert "private license" not in caplog.text


def test_missing_activation(inbox: Inbox):
    (inbox.activation / "devicesalt").unlink()
    with pytest.raises(ValueError, match="Activation"):
        inbox.fulfill(b"ticket")
    assert not (inbox.plugin / "calls").exists()


def test_watch_and_download(inbox: Inbox, monkeypatch: pytest.MonkeyPatch):
    monkeypatch.setenv("EBOOK_INBOX", str(inbox.folder))
    monkeypatch.setenv("EBOOK_LIBRARY", str(inbox.library))
    monkeypatch.setenv("EBOOK_PLUGIN", str(inbox.plugin))
    monkeypatch.setenv("EBOOK_ACTIVATION", str(inbox.activation))
    monkeypatch.setenv("EBOOK_POLL_SECONDS", "0.02")
    with TestClient(create_app()) as client:
        (inbox.folder / "new.ASCM").write_bytes(b"new book")
        deadline = time.monotonic() + 5
        while time.monotonic() < deadline:
            catalog = ET.fromstring(client.get("/opds").content)
            link = catalog.find("{*}entry/{*}link")
            if link is not None:
                assert client.get(link.attrib["href"]).content == b"new book"
                break
            time.sleep(0.02)
        else:
            pytest.fail("The watcher did not publish the book")

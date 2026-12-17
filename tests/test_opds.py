from pathlib import Path
from uuid import uuid4
from xml.etree import ElementTree as ET

import pytest
from fastapi.testclient import TestClient

from ebook_manager.app import create_app


@pytest.fixture
def client(tmp_path: Path, monkeypatch: pytest.MonkeyPatch):
    monkeypatch.setenv("EBOOK_LIBRARY", str(tmp_path / "library"))
    monkeypatch.setenv("EBOOK_INBOX", str(tmp_path / "inbox"))
    with TestClient(create_app()) as client:
        yield client


def test_empty_catalog(client: TestClient):
    response = client.get("/opds")
    assert response.status_code == 200
    assert (
        response.headers["content-type"]
        == "application/atom+xml;profile=opds-catalog;kind=acquisition"
    )
    root = ET.fromstring(response.content)
    assert root.tag == "{http://www.w3.org/2005/Atom}feed"
    assert root.findtext("{*}updated")
    assert not root.findall("{*}entry")
    assert client.get(f"/books/{uuid4()}").status_code == 404


def test_acquisition_links(client: TestClient, tmp_path: Path):
    folder = tmp_path / "library" / "Author"
    folder.mkdir(parents=True, exist_ok=True)
    (folder / "Qué & <Why>.EPUB").write_bytes(b"epub")
    (folder / "Other.pdf").write_bytes(b"pdf")
    (folder / "private.acsm").write_bytes(b"ticket")
    (folder / ".tmp.pdf").touch()
    (folder / ".pending").mkdir()
    (folder / ".pending" / "draft.epub").touch()
    (folder / "private.pdf").symlink_to(folder / "private.acsm")
    (folder / "linked").symlink_to(tmp_path)

    def entries():
        return ET.fromstring(client.get("/opds").content).findall("{*}entry")

    items = entries()
    assert [item.findtext("{*}title") for item in items] == ["Other", "Qué & <Why>"]
    ids = [item.findtext("{*}id") for item in items]
    assert len(set(ids)) == 2
    assert ids == [item.findtext("{*}id") for item in entries()]
    for item, mime, content in zip(
        items,
        ["application/pdf", "application/epub+zip"],
        [b"pdf", b"epub"],
        strict=True,
    ):
        link = item.find("{*}link")
        assert link is not None
        assert link.attrib["rel"] == "http://opds-spec.org/acquisition"
        assert link.attrib["type"] == mime
        response = client.get(link.attrib["href"])
        assert response.headers["content-type"] == mime
        assert response.content == content

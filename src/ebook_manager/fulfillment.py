"""Private bridge to the unmodified ACSM Input 0.1.1 release."""
import hashlib
from pathlib import Path
import subprocess
import sys
import tempfile
import zipfile

from .config import ManagerError

RELEASE_SHA256 = "69c1beb8f6072e9dac1dc191b9177ce7c664705b71a5e009a8f1c14cf19b6283"

# The release's main() discards both return values. Call its standalone functions
# in an isolated interpreter so an unsuccessful download cannot become a book.
BRIDGE = """
import os, sys
sys.path.insert(0, sys.argv[1])
import fulfill
from acsm_input.libadobe import update_account_path
update_account_path(sys.argv[2])
ok, reply = fulfill.fulfill(sys.argv[3])
if not ok or not fulfill.download(reply):
    sys.exit(1)
os.rename(sys.argv[4], sys.argv[5])
"""


def fulfill(source: Path, attempt: Path, release: Path, activation: Path) -> Path:
    if activation.stat().st_mode & 0o077:
        raise ManagerError("Activation directory must be private (mode 0700)")
    for name in ("device.xml", "activation.xml", "devicesalt"):
        if not (activation / name).is_file():
            raise ManagerError("Activation is incomplete")
    with tempfile.TemporaryDirectory(dir=attempt) as tools:
        with release.open("rb") as archive:
            if hashlib.file_digest(archive, "sha256").hexdigest() != RELEASE_SHA256:
                raise ManagerError("Unexpected ACSM Input release digest")
            archive.seek(0)
            with zipfile.ZipFile(archive) as bundle:
                bundle.extractall(tools)
        pending = attempt / "downloading"
        pending.mkdir()
        ready = attempt / "ready"
        subprocess.run(
            [sys.executable, "-I", "-c", BRIDGE, tools, str(activation), str(source),
             str(pending), str(ready)], cwd=pending, stdin=subprocess.DEVNULL,
            stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=180, check=True,
        )
    return ready

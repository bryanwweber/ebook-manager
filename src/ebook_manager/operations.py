from contextlib import contextmanager
import fcntl
import logging
import os
from pathlib import Path
import subprocess

from .config import ManagerError

LOG = logging.getLogger(__name__)


@contextmanager
def library_lock(library: Path):
    """Serialize operations in this application for the same library."""
    fd = os.open(library, os.O_RDONLY | os.O_DIRECTORY)
    try:
        try:
            fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError as error:
            raise ManagerError(f"Another ebook-manager operation is using {library}") from error
        yield
    finally:
        os.close(fd)


def run(
    args: list[str],
    *,
    label: str,
    capture: bool = False,
    input_text: str | None = None,
) -> str:
    LOG.debug("Running %s", label)
    try:
        result = subprocess.run(
            args,
            check=True,
            input=input_text,
            stdout=subprocess.PIPE if capture else None,
            encoding="utf-8",
        )
    except FileNotFoundError as error:
        raise ManagerError(f"Executable not found: {args[0]} ({label})") from error
    except subprocess.CalledProcessError as error:
        raise ManagerError(f"{label} exited with status {error.returncode}") from error
    return result.stdout or ""

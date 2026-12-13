from contextlib import contextmanager
import fcntl
import os
from pathlib import Path

from .config import ManagerError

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

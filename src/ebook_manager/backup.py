import logging
from pathlib import Path
import re

from .config import Config, ManagerError
from .operations import run

LOG = logging.getLogger(__name__)


def backup_destination(config: Config) -> str:
    remote = config.table("backup").get("remote")
    if not isinstance(remote, str) or not re.fullmatch(r"[\w][\w .-]*:.*", remote) or not remote.isprintable():
        raise ManagerError("Set backup.remote to an existing rclone remote and path (remote:path)")
    return remote


def backup_library(snapshot: Path, remote: str) -> None:
    LOG.info("Copying snapshot to the rclone backup")
    run(["rclone", "copy", str(snapshot), remote], label="rclone backup")
    LOG.info("Backup completed")

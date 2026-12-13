from dataclasses import dataclass
import logging
from pathlib import Path, PurePosixPath
import re
import shlex

from .config import Config, ManagerError
from .operations import run

LOG = logging.getLogger(__name__)
SSH_OPTIONS = ("-o", "BatchMode=yes")


@dataclass(frozen=True)
class Deployment:
    host: str
    path: PurePosixPath
    container: str

    @classmethod
    def from_config(cls, config: Config):
        settings = config.table("deploy")
        host = settings.get("host")
        path = settings.get("path")
        container = settings.get("container")
        if not isinstance(host, str) or not re.fullmatch(r"(?:[A-Za-z0-9_][\w.-]*@)?[A-Za-z0-9_][\w.-]*", host, re.ASCII):
            raise ManagerError("Set deploy.host to an SSH alias or a [user@]hostname")
        if not isinstance(path, str) or not path.isprintable():
            raise ManagerError("Set deploy.path to the absolute remote library directory")
        directory = PurePosixPath(path)
        if directory.anchor != "/" or directory == PurePosixPath("/") or ".." in directory.parts:
            raise ManagerError("Set deploy.path to an absolute remote library directory below /")
        if not isinstance(container, str) or not re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9_.-]*", container):
            raise ManagerError("Set deploy.container to the designated Docker container name")
        return cls(host, directory, container)

    def publish(self, snapshot: Path) -> None:
        LOG.info("Copying snapshot to the ebook host")
        run(
            [
                "rsync", "--recursive", "--times", "--omit-dir-times", "--checksum",
                "--delay-updates", "--secluded-args",
                "--rsh", shlex.join(("ssh", *SSH_OPTIONS)),
                f"{snapshot}/", f"{self.host}:{self.path}/",
            ],
            label="rsync deployment",
        )
        LOG.info("Restarting the ebook service")
        restart = shlex.join(("docker", "restart", "--", self.container))
        run(["ssh", *SSH_OPTIONS, "--", self.host, restart], label="ebook service restart")
        LOG.info("Deployment completed")

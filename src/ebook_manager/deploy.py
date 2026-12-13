from dataclasses import dataclass
import json
import logging
import math
from pathlib import Path, PurePosixPath
import re
import shlex
import shutil

from .config import Config, ManagerError
from .operations import run

LOG = logging.getLogger(__name__)
SSH_OPTIONS = ("-o", "BatchMode=yes")


@dataclass(frozen=True)
class RestartWorkflow:
    repository: str
    workflow: str
    ref: str
    inputs: dict[str, str | bool | int | float]

    @classmethod
    def from_config(cls, settings: dict):
        if not isinstance(settings, dict):
            raise ManagerError("[deploy.restart] must be a TOML table")
        repository = settings.get("repository")
        workflow = settings.get("workflow")
        ref = settings.get("ref")
        inputs = settings.get("inputs", {})
        if (
            not isinstance(repository, str)
            or not re.fullmatch(r"[A-Za-z0-9-]+/[A-Za-z0-9_.-]+", repository)
            or repository.endswith(("/.", "/.."))
        ):
            raise ManagerError("Set deploy.restart.repository to the GitHub repository (OWNER/REPO)")
        if not isinstance(workflow, str) or not re.fullmatch(r"(?:[0-9]+|[A-Za-z0-9_.-]+\.ya?ml)", workflow):
            raise ManagerError("Set deploy.restart.workflow to the workflow filename or quoted numeric ID")
        if not isinstance(ref, str) or not ref.strip() or not ref.isprintable():
            raise ManagerError("Set deploy.restart.ref to the workflow's branch or tag")
        if not isinstance(inputs, dict) or any(
            not isinstance(value, (str, bool, int, float))
            or (isinstance(value, float) and not math.isfinite(value))
            for value in inputs.values()
        ):
            raise ManagerError("deploy.restart.inputs must be a table of workflow input values")
        return cls(repository, workflow, ref, inputs)

    def dispatch_and_watch(self) -> None:
        endpoint = f"repos/{self.repository}/actions/workflows/{self.workflow}/dispatches"
        payload: dict[str, object] = {"ref": self.ref, "return_run_details": True}
        if self.inputs:
            payload["inputs"] = self.inputs
        LOG.info("Dispatching restart workflow %s in %s", self.workflow, self.repository)
        run_id = run(
            ["gh", "api", "--hostname", "github.com", "--method", "POST", endpoint,
             "--input", "-", "--jq", ".workflow_run_id"],
            label="GitHub restart workflow dispatch",
            capture=True,
            input_text=json.dumps(payload),
        ).strip()
        if not re.fullmatch(r"[1-9][0-9]*", run_id):
            raise ManagerError(
                "GitHub did not return a restart workflow run ID. Check the Actions page before retrying."
            )

        LOG.info("Watching restart workflow at https://github.com/%s/actions/runs/%s", self.repository, run_id)
        run(
            ["gh", "run", "watch", run_id, "--repo", f"github.com/{self.repository}", "--exit-status"],
            label=f"GitHub restart workflow run {run_id}",
        )


@dataclass(frozen=True)
class Deployment:
    host: str
    path: PurePosixPath
    restart: RestartWorkflow

    @classmethod
    def from_config(cls, config: Config):
        settings = config.table("deploy")
        host = settings.get("host")
        path = settings.get("path")
        if not isinstance(host, str) or not re.fullmatch(r"(?:[A-Za-z0-9_][\w.-]*@)?[A-Za-z0-9_][\w.-]*", host, re.ASCII):
            raise ManagerError("Set deploy.host to an SSH alias or a [user@]hostname")
        if not isinstance(path, str) or not path.isprintable():
            raise ManagerError("Set deploy.path to the absolute remote library directory")
        directory = PurePosixPath(path)
        if directory.anchor != "/" or directory == PurePosixPath("/") or ".." in directory.parts:
            raise ManagerError("Set deploy.path to an absolute remote library directory below /")
        return cls(host, directory, RestartWorkflow.from_config(settings.get("restart", {})))

    def publish(self, snapshot: Path) -> None:
        if not shutil.which("gh"):
            raise ManagerError("Install the GitHub CLI (gh) to dispatch the restart workflow")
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
        self.restart.dispatch_and_watch()
        LOG.info("Deployment completed")

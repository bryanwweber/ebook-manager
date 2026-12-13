from importlib.resources import files
from pathlib import Path
import os
import tomllib


class ManagerError(Exception):
    """An operation could not complete."""


def default_config_path() -> Path:
    root = Path(os.environ.get("XDG_CONFIG_HOME") or Path.home() / ".config")
    return root / "ebook-manager" / "config.toml"


def bundled_guidelines() -> str:
    return files("ebook_manager").joinpath("AGENTS.md").read_text(encoding="utf-8")


class Config:
    def __init__(self, path: Path):
        self.path = path.expanduser().absolute()
        with self.path.open("rb") as config:
            self.data = tomllib.load(config)

        local = self.table("metadata").get("guidelines")
        local_path = self.resolve_path(local) if local is not None else self.path.with_name("AGENTS.md")
        self.guidelines = bundled_guidelines()
        if local is not None or local_path.is_file():
            self.guidelines += "\n" + local_path.read_text(encoding="utf-8")

    def table(self, name: str) -> dict:
        value = self.data.get(name, {})
        if not isinstance(value, dict):
            raise ManagerError(f"[{name}] must be a TOML table")
        return value

    def resolve_path(self, value: str) -> Path:
        if not isinstance(value, str) or not value.strip():
            raise ManagerError("Configured paths must be nonempty strings")
        return (self.path.parent / Path(value).expanduser()).resolve()

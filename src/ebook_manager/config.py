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

    def library(self) -> Path:
        library = self.resolve_path(self.table("library").get("path"))
        if not (library / "metadata.db").is_file():
            raise ManagerError(f"Calibre metadata.db was not found in {library}")
        if (library / "metadata.db").is_symlink():
            raise ManagerError(f"Calibre metadata.db must be a regular file in {library}")
        return library

    def scratch_dir(self, library: Path) -> Path:
        cache = Path(os.environ.get("XDG_CACHE_HOME") or Path.home() / ".cache")
        path = self.resolve_path(self.table("library").get("scratch_dir", str(cache / "ebook-manager")))
        if path == library or path.is_relative_to(library):
            raise ManagerError("library.scratch_dir must be outside the Calibre library")
        path.mkdir(mode=0o700, parents=True, exist_ok=True)
        return path

    def command(self, name: str) -> list[str]:
        value = self.table("calibre").get(name, [name])
        if not isinstance(value, list) or not value or not all(
            isinstance(item, str) and item for item in value
        ):
            raise ManagerError(f"calibre.{name} must be a nonempty array of command arguments")
        return value

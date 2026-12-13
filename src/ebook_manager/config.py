from pathlib import Path
import os
import tomllib


class ManagerError(Exception):
    """An operation could not complete."""


def default_config_path() -> Path:
    root = Path(os.environ.get("XDG_CONFIG_HOME") or Path.home() / ".config")
    return root / "ebook-manager" / "config.toml"


class Config:
    def __init__(self, path: Path):
        self.path = path.expanduser().absolute()
        with self.path.open("rb") as config:
            self.data = tomllib.load(config)

    def table(self, name: str) -> dict:
        value = self.data.get(name, {})
        if not isinstance(value, dict):
            raise ManagerError(f"[{name}] must be a TOML table")
        return value

    def resolve_path(self, value: str) -> Path:
        if not isinstance(value, str) or not value.strip():
            raise ManagerError("Configured paths must be nonempty strings")
        return (self.path.parent / Path(value).expanduser()).resolve()

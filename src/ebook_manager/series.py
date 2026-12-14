"""Keep series feed IDs stable when their display names change."""
from datetime import datetime, timezone
import json
from pathlib import Path
import tempfile

from .config import ManagerError
from .native import series_membership


def series_aliases(library):
    try:
        return json.loads((library / "series-aliases.json").read_text(encoding="utf-8"))
    except FileNotFoundError:
        return {}


def rename_series(library, old_name, new_name):
    current = series_membership(old_name)
    renamed = series_membership(new_name)
    aliases = series_aliases(library)
    ids = {
        membership["id"]
        for sidecar in (library / "books").glob("*/metadata.json")
        for membership in json.loads(sidecar.read_text(encoding="utf-8")).get("series", [])
    }
    known = ids | aliases.keys()
    if current["id"] not in known:
        raise ManagerError(f"Unknown series {old_name!r}")
    stable_id = aliases.get(current["id"], current)["id"]
    if renamed["id"] in known and aliases.get(renamed["id"], renamed)["id"] != stable_id:
        raise ManagerError(f"Series name {renamed['name']!r} belongs to a different series")

    entry = {
        "id": stable_id,
        "name": renamed["name"],
        "updated": datetime.now(timezone.utc).isoformat(timespec="seconds").replace("+00:00", "Z"),
    }
    names = {key for key, target in aliases.items() if target["id"] == stable_id}
    names.update((current["id"], renamed["id"]))
    aliases.update(dict.fromkeys(names, entry))
    with tempfile.NamedTemporaryFile("w", dir=library, encoding="utf-8", delete=False) as staging:
        json.dump(aliases, staging, ensure_ascii=False, indent=2)
    Path(staging.name).replace(library / "series-aliases.json")
    return stable_id

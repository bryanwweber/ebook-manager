import argparse
import json
import logging
import os
from pathlib import Path
import sys
import sqlite3

from .backup import backup_destination, backup_library
from .calibre import Calibre
from .config import Config, ManagerError, bundled_guidelines, default_config_path
from .deploy import Deployment
from .inbox import run_intake
from .metadata import aliases_for, calibre_fields, import_books, normalization_plan, review_metadata
from .operations import library_lock
from .snapshot import finalize_snapshot, library_snapshot

LOG = logging.getLogger(__name__)


def positive_id(raw: str) -> int:
    try:
        value = int(raw)
    except ValueError:
        raise argparse.ArgumentTypeError("expected a positive Calibre book ID") from None
    if value < 1:
        raise argparse.ArgumentTypeError("expected a positive Calibre book ID")
    return value


def path_arg(raw: str) -> Path:
    return Path(raw).expanduser().resolve()


def required_file(path: Path) -> Path:
    if not path.is_file():
        raise ManagerError(f"File not found: {path}")
    return path


def print_json(value):
    print(json.dumps(value, indent=2, ensure_ascii=False), flush=True)


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(description="Manage a local Calibre library")
    parser.add_argument("--config", type=Path, help="TOML configuration file")
    parser.add_argument("-v", "--verbose", action="store_true", help="Log external operations")
    commands = parser.add_subparsers(dest="command", required=True)
    commands.add_parser("guidelines", help="Show packaged and local operating instructions")

    commands.add_parser("import-inbox", help="Reconcile the synchronized inbox into native storage")
    jobs = commands.add_parser("jobs", help="Inspect or retry native intake jobs")
    actions = jobs.add_subparsers(dest="action", required=True)
    actions.add_parser("list")
    actions.add_parser("retry").add_argument("id")

    review = commands.add_parser("review", help="Review native book metadata")
    review_actions = review.add_subparsers(dest="action", required=True)
    review_actions.add_parser("list")
    apply_review = review_actions.add_parser("apply")
    apply_review.add_argument("id", help="Intake job ID")
    apply_review.add_argument("--title")
    apply_review.add_argument("--author", action="append", help="Repeat in reading order")

    add = commands.add_parser("import", help="Check for existing editions and import ebook files")
    add.add_argument("files", nargs="+", type=path_arg)
    add.add_argument("--dry-run", action="store_true", help="Preview imports and matches")
    add.add_argument("--allow-duplicate", action="store_true", help="Add reviewed matches as separate records")

    audit = commands.add_parser("audit", help="Check library integrity and review metadata")
    audit.add_argument("--json", action="store_true", help="Include the full catalog as JSON")

    normalize = commands.add_parser("normalize", help="Preview or apply deterministic metadata changes")
    mode = normalize.add_mutually_exclusive_group()
    mode.add_argument("--dry-run", action="store_true", help="Print changes (the default)")
    mode.add_argument("--apply", action="store_true", help="Apply the displayed changes")
    normalize.add_argument("--search", help="Calibre search expression to limit the selection")

    show = commands.add_parser("show", help="Show metadata for a book ID")
    show.add_argument("id", type=positive_id)
    show.add_argument("--opf", action="store_true")

    fetch = commands.add_parser("fetch", help="Fetch metadata suggestions for a reviewed edition")
    fetch.add_argument("--title")
    fetch.add_argument("--authors")
    fetch.add_argument("--isbn")
    fetch.add_argument("--identifier", action="append", default=[], metavar="TYPE:VALUE")
    fetch.add_argument("--cover", type=path_arg, help="Save a suggested cover to this path")
    fetch.add_argument("--opf", action="store_true")

    edit = commands.add_parser("set-metadata", help="Apply reviewed field values or an OPF file")
    edit.add_argument("id", type=positive_id)
    edit.add_argument("--field", action="append", default=[], metavar="FIELD:VALUE")
    edit.add_argument("--opf", type=path_arg)

    embed = commands.add_parser("embed", help="Embed library metadata into existing ebook formats")
    embed.add_argument("ids", nargs="+", type=positive_id)

    add_format = commands.add_parser("add-format", help="Add a format to a reviewed book record")
    add_format.add_argument("id", type=positive_id)
    add_format.add_argument("file", type=path_arg)

    convert = commands.add_parser("convert", help="Convert an ebook to a new output file")
    convert.add_argument("input", type=path_arg)
    convert.add_argument("output", type=path_arg)

    commands.add_parser("backup", help="Copy a verified library snapshot to the rclone remote")
    commands.add_parser("deploy", help="Deploy a verified snapshot and restart the ebook service")
    commands.add_parser("sync", help="Back up and deploy a single verified library snapshot")
    return parser


def audit_library(calibre: Calibre, as_json: bool) -> int:
    scratch = calibre.config.scratch_dir(calibre.library)
    with library_snapshot(calibre.library, scratch) as snapshot:
        staged = Calibre(calibre.config, snapshot)
        integrity = staged.integrity_report()
        books = staged.books(prefix=calibre.library)
    review, duplicates = review_metadata(books)
    if as_json:
        print_json({"integrity": integrity, "duplicates": duplicates, "review": review, "books": books})
    else:
        print(f"{len(books)} books, {len(integrity)} integrity findings, "
              f"{len(duplicates)} duplicate match groups, {len(review)} records to review")
        for row in integrity:
            print(" | ".join(repr(value) for value in row))
        for group in duplicates:
            print(f"Matching records {group['ids']} for {group['match']!r}")
        for book in review:
            print(f"#{book['id']} {book['title']!r} ({', '.join(book['issues'])})")
    return int(bool(integrity))


def transfer_library(calibre: Calibre, command: str) -> int:
    config = calibre.config
    remote = backup_destination(config) if command in {"backup", "sync"} else None
    deployment = Deployment.from_config(config) if command in {"deploy", "sync"} else None

    with library_snapshot(calibre.library, config.scratch_dir(calibre.library)) as snapshot:
        findings = Calibre(config, snapshot).integrity_report()
        if findings:
            for row in findings:
                LOG.error("%s", " | ".join(repr(value) for value in row))
            raise ManagerError("Resolve the library integrity findings before transferring")
        finalize_snapshot(snapshot)
        if remote is not None:
            backup_library(snapshot, remote)
        if deployment is not None:
            deployment.publish(snapshot)
    return 0


def normalize_library(calibre: Calibre, search: str | None, apply: bool) -> int:
    aliases = aliases_for(calibre.config.table("metadata"))
    plan = normalization_plan(calibre.books(search), aliases)
    print_json(plan)
    if apply and plan:
        for change in plan:
            LOG.info("Updating metadata for book #%s", change["id"])
            calibre.set_fields(change["id"], calibre_fields(change["fields"]))
        pending = normalization_plan(calibre.books(), aliases)
        affected = {change["id"] for change in plan}
        unverified = [change["id"] for change in pending if change["id"] in affected]
        if unverified:
            raise ManagerError(f"Updates still need review for book IDs {unverified}")
    return 0


def fetch_metadata(calibre: Calibre, args: argparse.Namespace) -> None:
    if not (args.title or args.authors or args.isbn or args.identifier):
        raise ManagerError("Provide a title, authors, ISBN, or edition identifier for a metadata search")
    options = []
    for name in ("title", "authors", "isbn", "cover"):
        value = getattr(args, name)
        if value:
            if name == "cover":
                require_new_output(value, calibre.library)
            options.append(f"--{name}={value}")
    options.extend(f"--identifier={value}" for value in args.identifier)
    if args.opf:
        options.append("--opf")
    calibre.tool("fetch-ebook-metadata", *options)


def require_new_output(path: Path, library: Path) -> None:
    if not path.parent.is_dir() or path.exists() or path.is_relative_to(library):
        raise ManagerError(f"Choose a new output file in an existing directory outside the library: {path}")


def run_command(args: argparse.Namespace, calibre: Calibre) -> int:
    match args.command:
        case "import":
            return import_books(calibre, args.files, args.dry_run, args.allow_duplicate)
        case "audit":
            return audit_library(calibre, args.json)
        case "normalize":
            return normalize_library(calibre, args.search, args.apply)
        case "show":
            flags = ["--as-opf"] if args.opf else []
            calibre.db("show_metadata", *flags, str(args.id))
        case "fetch":
            fetch_metadata(calibre, args)
        case "set-metadata":
            if not (args.opf or args.field):
                raise ManagerError("Provide an OPF file or at least one field to update")
            opf = required_file(args.opf) if args.opf else None
            print(calibre.set_fields(args.id, args.field, opf), end="")
        case "embed":
            calibre.db("embed_metadata", *(str(book_id) for book_id in args.ids))
        case "add-format":
            calibre.db("add_format", "--dont-replace", str(args.id), str(required_file(args.file)))
        case "convert":
            require_new_output(args.output, calibre.library)
            calibre.tool("ebook-convert", str(required_file(args.input)), str(args.output))
        case "backup" | "deploy" | "sync":
            return transfer_library(calibre, args.command)
        case _:
            raise ManagerError(f"Unknown command {args.command!r}")
    return 0


def main() -> int:
    args = build_parser().parse_args()
    logging.basicConfig(level=logging.DEBUG if args.verbose else logging.INFO, format="%(levelname)s %(message)s")
    configured = args.config or os.environ.get("EBOOK_MANAGER_CONFIG")
    config_path = Path(configured).expanduser() if configured else default_config_path()
    try:
        if args.command == "guidelines" and not configured and not config_path.exists():
            print(bundled_guidelines(), end="")
            return 0
        config = Config(config_path)
        if args.command == "guidelines":
            print(config.guidelines, end="")
            return 0
        if args.command in {"import-inbox", "jobs", "review"}:
            return run_intake(config, args)
        library = config.library()
        with library_lock(library):
            return run_command(args, Calibre(config, library))
    except (ManagerError, OSError, ValueError, sqlite3.Error) as error:
        LOG.error("%s", error)
        return 1
    except KeyboardInterrupt:
        print(file=sys.stderr)
        LOG.error("Interrupted")
        return 130

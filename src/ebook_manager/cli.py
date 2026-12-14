import argparse
import logging
import os
from pathlib import Path
import sys
import sqlite3

from .config import Config, ManagerError, default_config_path
from .inbox import run_intake
from .worker import run_worker, health

LOG = logging.getLogger(__name__)


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(description="Manage native ebook intake and review")
    parser.add_argument("--config", type=Path, help="TOML configuration file")
    parser.add_argument("-v", "--verbose", action="store_true", help="Log external operations")
    commands = parser.add_subparsers(dest="command", required=True)

    commands.add_parser("import-inbox", help="Reconcile the synchronized inbox into native storage")
    commands.add_parser("worker", help="Continuously reconcile the native inbox")
    commands.add_parser("health", help="Check worker storage and the job ledger")
    commands.add_parser("serve", help="Serve the OPDS catalog and run intake")
    jobs = commands.add_parser("jobs", help="Inspect or retry native intake jobs")
    actions = jobs.add_subparsers(dest="action", required=True)
    actions.add_parser("list")
    actions.add_parser("retry").add_argument("id")

    series = commands.add_parser("series", help="Manage OPDS series")
    rename = series.add_subparsers(dest="action", required=True).add_parser("rename")
    rename.add_argument("old_name")
    rename.add_argument("new_name")

    review = commands.add_parser("review", help="Review native book metadata")
    review_actions = review.add_subparsers(dest="action", required=True)
    review_actions.add_parser("list")
    apply_review = review_actions.add_parser("apply")
    apply_review.add_argument("id", help="Intake job ID")
    apply_review.add_argument("--title")
    apply_review.add_argument("--author", action="append", help="Repeat in reading order")

    apply_review.add_argument("--series", nargs="+", action="append", metavar="VALUE",
                              help="Replace memberships with NAME [POSITION], repeat per series")
    return parser


def main() -> int:
    args = build_parser().parse_args()
    logging.basicConfig(level=logging.DEBUG if args.verbose else logging.INFO, format="%(levelname)s %(message)s")
    configured = args.config or os.environ.get("EBOOK_MANAGER_CONFIG")
    config_path = Path(configured).expanduser() if configured else default_config_path()
    try:
        config = Config(config_path)
        if args.command == "serve":
            import uvicorn
            from .opds import application
            uvicorn.run(application(config), host="0.0.0.0", port=8080)
            return 0
        if args.command == "review" and args.action == "apply" and any(len(v) > 2 for v in args.series or []):
            raise ManagerError("Each --series takes NAME and an optional numeric POSITION")
        if args.command == "worker":
            return run_worker(config)
        if args.command == "health":
            return health(config)
        return run_intake(config, args)
    except (ManagerError, OSError, ValueError, sqlite3.Error) as error:
        LOG.error("%s", error)
        return 1
    except KeyboardInterrupt:
        print(file=sys.stderr)
        LOG.error("Interrupted")
        return 130

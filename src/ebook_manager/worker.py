"""Container entry points for native ingestion."""
from argparse import Namespace
from contextlib import closing
import logging
import os
import signal
import sqlite3
from threading import Event

from .config import ManagerError
from .inbox import run_intake


def run_worker(config, stopped=None):
    interval = config.table("intake").get("poll_seconds", 60)
    if type(interval) is not int or interval < 1:
        raise ManagerError("intake.poll_seconds must be a positive integer")
    if stopped is None:
        stopped = Event()
        for sig in (signal.SIGTERM, signal.SIGINT):
            signal.signal(sig, lambda *_: stopped.set())
    while not stopped.is_set():
        # Quarantined jobs are reported by each scan and need operator review.
        try:
            run_intake(config, Namespace(command="import-inbox"), stopped.is_set)
        except (ManagerError, OSError, sqlite3.Error):
            logging.exception("Inbox scan failed")
        stopped.wait(interval)
    return 0


def health(config):
    cfg = config.table("intake")
    for key in ("inbox", "library", "state"):
        path = config.resolve_path(cfg.get(key))
        permissions = os.R_OK | os.X_OK
        if key != "inbox":
            permissions |= os.W_OK
        if not path.is_dir() or not os.access(path, permissions):
            raise ManagerError(f"Worker cannot access the {key} mount")
    ledger = config.resolve_path(cfg["state"]) / "jobs.sqlite"
    with closing(sqlite3.connect(ledger.as_uri() + "?mode=ro", uri=True)) as db:
        db.execute("SELECT id FROM jobs LIMIT 1").fetchone()
    return 0

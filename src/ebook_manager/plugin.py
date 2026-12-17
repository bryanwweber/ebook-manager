"""Run ACSM Input's standalone functions in a private working directory."""

import sys
from importlib import import_module


def main(plugin: str, activation: str, ticket: str) -> None:
    sys.path.insert(0, plugin)
    standalone = import_module("fulfill")
    import_module("acsm_input.libadobe").update_account_path(activation)

    # The upstream CLI exits successfully even when the download fails.
    success, reply = standalone.fulfill(ticket)
    if not success or not standalone.download(reply):
        raise SystemExit(1)


if __name__ == "__main__":
    main(*sys.argv[1:])

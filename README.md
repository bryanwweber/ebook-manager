# Ebook Manager

Ebook Manager is a Python CLI for an existing local Calibre library on Linux.
It inspects new ebooks for possible matches, previews metadata changes, checks
library integrity, and sends a consistent snapshot to backup and hosting destinations.

## Install

Use Python 3.11+ and uv. From this checkout, install the CLI on your user PATH
with `uv tool install .`. Use `uv tool update-shell` if uv's tool bin directory
is missing from your PATH. To install directly from GitHub, run
`uv tool install 'git+https://github.com/bryanwweber/ebook-manager.git@main'`.
For development, use `uv sync --locked` and
`uv run ebook-manager --help`.

Copy [config.toml](config.toml) to `~/.config/ebook-manager/config.toml` or
`$XDG_CONFIG_HOME/ebook-manager/config.toml` and set `library.path`. Use
`--config /path/to/config.toml` before a command or set `EBOOK_MANAGER_CONFIG` to
select another file. Relative paths in TOML are based on the config directory.

Native Calibre commands are resolved on PATH. For Flatpak, set the command
prefixes in the config and grant the Flatpak access to the same absolute
library, inbox, output, and scratch paths used by Ebook Manager. The scratch
directory defaults to `$XDG_CACHE_HOME/ebook-manager` or
`~/.cache/ebook-manager`. It must be outside the library.

`ebook-manager guidelines` loads the installed `AGENTS.md` and appends local
conventions from `metadata.guidelines` or from an `AGENTS.md` next to the
configuration. Calibre metadata rules are expressed separately as TOML aliases.

## Workflow

Close the Calibre GUI, content server, and any other writers for this library
before running the workflow. Ebook Manager serializes its own operations per
library.

```sh
ebook-manager import --dry-run ~/Downloads/*.epub
ebook-manager import ~/Downloads/*.epub
ebook-manager audit --json
ebook-manager normalize --dry-run
ebook-manager normalize --apply
ebook-manager audit
```

Import compares title and authors plus known edition identifiers, including
equivalent ISBN-10 and ISBN-13 values. It reports and skips matches both in the
library and among the selected inputs. After review, use `add-format BOOK_ID
FILE` to attach a format without replacing an existing one, or
`import --allow-duplicate FILE` to keep a confirmed separate edition.

Normalization cleans whitespace and Unicode and applies configured spellings
for titles, authors, author sorting, series, tags, and publishers. It leaves
edition identifiers, covers, descriptions, and numbering for review. Use
`normalize --search 'series:"Example"'` to limit the selected records.
`audit --json` includes the catalog, candidate duplicate groups, metadata
findings, and file integrity results. File integrity findings give audit a
nonzero exit status. Calibre's integrity checker runs against a temporary copy
because the checker can vacuum the database.

Use `show BOOK_ID --opf` to inspect a record and `fetch --isbn ISBN --opf` to
request online suggestions. Apply a reviewed OPF with `set-metadata BOOK_ID
--opf FILE` or update fields with repeated `--field FIELD:VALUE` arguments.
For example, `--field 'series_index:2' --field 'cover:/path/to/cover.jpg'`
updates the numbering and cover on the selected record. Apply reviewed library
metadata to ebook files with `embed BOOK_ID`. Generate a separate format with
`convert INPUT OUTPUT` and add it to the library with `add-format`.

See the [Calibre command-line manual](https://manual.calibre-ebook.com/generated/en/calibredb.html)
for metadata field syntax, search expressions, and supported formats.

## Backup and deployment

Set `backup.remote` to a configured rclone destination such as
`backup:ebooks/calibre`. For deployment, set `deploy.host` to the ebook server's
SSH alias or Tailscale hostname, `deploy.path` to an existing absolute library
directory on the host, and `[deploy.restart]` to your existing GitHub Actions
workflow. Set `repository` to `OWNER/REPO`, `workflow` to the workflow filename
or quoted numeric ID, and `ref` to its branch or tag. If the workflow accepts
inputs, set them in `[deploy.restart.inputs]` using its `workflow_dispatch`
input names. Move a former `deploy.container` value to a workflow input only
if the workflow expects a container name.

The SSH identity needs write access to the remote library directory. The host
and laptop both need an rsync version that supports `--secluded-args` (also
called `--protect-args`). Install `gh` on the laptop and authenticate with
`gh auth login` using an account that can dispatch and watch workflow runs in
the restart repository. Keep credentials in rclone, SSH, and `gh`.

```sh
ebook-manager backup  # rclone copy
ebook-manager deploy  # rsync, then dispatch and watch the restart workflow
ebook-manager sync    # backup, deploy, and restart using one snapshot
```

Audit and transfers require scratch space for a local copy of the library.
The application reserves the Calibre SQLite databases against concurrent
writes while it copies the databases and book files. It discards the snapshot
if it detects changes in the source files during staging. Keep other library
writers closed because file changes outside SQLite are independent of these
locks. A failed integrity check blocks transfers. A failed backup blocks
deployment in `sync`, and a failed rsync blocks the restart. Either transfer
can be retried from a fresh snapshot.

Both transfers copy new or changed files and retain destination-only files.
Use a read-only mount for ebook services that support one. Rsync delays
publishing changed files until the end of the transfer. After rsync completes,
Ebook Manager dispatches the restart via `gh api` and waits for that specific
run via `gh run watch --exit-status`. If the workflow fails, the files have
already reached the host. Review the run before retrying.

## Native intake on Aurora

Enable the example `[intake]` table in config.toml and create the inbox before
pairing it with Android. Only the inbox is shared with Syncthing. The worker
retains the source there so processing does not propagate phone deletions.
Use separate private paths for job state, the native library and authorization.
The existing Calibre commands still target the legacy library. Native intake
requires no Calibre binaries and never sends new content to the legacy backup.

Install the optional fulfillment dependencies with `uv tool install '.[acsm]'`
from this checkout. Download the complete `ACSM_Input_v0.1.1.zip` asset from
[upstream](https://github.com/Leseratte10/acsm-calibre-plugin/releases/tag/v0.1.1)
to the configured release path. The adapter checks its SHA-256 digest and
extracts the complete GPLv3 archive privately for each attempt. This package
does not redistribute the plugin. For enrollment, extract a separate copy and
follow the release README's standalone ByteBooks registration instructions
interactively. Keep activation.xml, device.xml and devicesalt in a directory
owned by the worker with mode 0700. Existing Adobe activations require checking
against the upstream ByteBooks migration instructions.

Run `ebook-manager import-inbox` to reconcile completed inputs. Files are
recognized by content. EPUB title and author information comes from its package
document. PDFs receive basic signature checks and require metadata review.
Inspect receipts with `ebook-manager jobs list`; a failed job retains its
private source. Check the account before explicitly running `jobs retry ID`
after an uncertain fulfillment. Automatic polling skips failures, and the
worker limits fulfillment to three attempts per input digest. Recovery reuses
confirmed output and imports identical bytes once. Use `review list` and
`review apply ID --title TITLE --author AUTHOR` to approve a separate edition
or supply missing metadata. Repeat the author option in reading order.

Native books live under `books/BOOK_ID/` with original bytes and metadata.json.
Acquisition defaults to unknown. Keep this private collection and intake state
outside ordinary backups and web roots until publication and retention policies
are configured. Fulfillment does not return a loan or authorize a reader.

For unattended laptop use, copy systemd/ebook-manager-intake.{service,timer}
to ~/.config/systemd/user/, adjust ExecStart if the uv tool bin directory is
custom, then run `systemctl --user daemon-reload` and
`systemctl --user enable --now ebook-manager-intake.timer`. Configure user
lingering if the timer must run while logged out. Review receipts with the CLI
and service failures with `journalctl --user -u ebook-manager-intake.service`.

### Migration checkpoint

The first milestone ends at private native ingestion. Inventory on the actual
Aurora machine still needs to establish installed plugins beyond ACSM Input,
custom columns, format counts, library size, Syncthing folder mode, backup
destination, and reader support for protected EPUB/PDF and OPDS. Validate a
completed phone transfer, a service restart and an authorized reader before
cutover. The native index, read-only Calibre migration, OPDS generations,
retention-aware backup and server deployment belong to subsequent phases.
Production remains managed in apps-deploy and requires separate approval.

Run the synthetic intake checks with
`uv run --locked --extra acsm python -m unittest discover -s tests -v`.

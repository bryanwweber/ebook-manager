# Ebook Manager

Ebook Manager is a Python CLI for an existing local Calibre library on Linux.
It inspects new ebooks for possible matches, previews metadata changes, and
checks the library's files and catalog.

## Install

Use Python 3.11+ and uv. From this checkout, install the CLI on your user PATH
with `uv tool install .`. Use `uv tool update-shell` if uv's tool bin directory
is missing from your PATH. For development, use `uv sync --locked` and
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
nonzero exit status.

Use `show BOOK_ID --opf` to inspect a record and `fetch --isbn ISBN --opf` to
request online suggestions. Apply a reviewed OPF with `set-metadata BOOK_ID
--opf FILE` or update fields with repeated `--field FIELD:VALUE` arguments.
For example, `--field 'series_index:2' --field 'cover:/path/to/cover.jpg'`
updates the numbering and cover on the selected record. Apply reviewed library
metadata to ebook files with `embed BOOK_ID`. Generate a separate format with
`convert INPUT OUTPUT` and add it to the library with `add-format`.

See the [Calibre command-line manual](https://manual.calibre-ebook.com/generated/en/calibredb.html)
for metadata field syntax, search expressions, and supported formats.

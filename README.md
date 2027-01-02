# Ebook Manager

Point an OPDS reader at `http://localhost:8080/opds` to browse and download
EPUBs and PDFs. One Go process serves the library and watches an inbox for
DRM-free EPUBs and ACSM tickets. The scratch image runs as UID and GID 10001. It includes
a static executable, a CA bundle for HTTPS, empty data directories,
and the [license notices and matching source](#license).

## Library size and concurrent use

The service is designed for one operator managing hundreds to a few
thousand books, with occasional metadata edits. Run one process per library.
The inbox processes one file at a time. You can save while a distributor
fulfills a ticket or the service prepares a book. Saves and local import
publication take turns, so a save may wait briefly for registration.

Readers can browse and download during imports and edits. An open download
finishes with its original bytes. New downloads wait briefly during
replacement so they open the corresponding file and catalog revision.
A stale edit must be reviewed again if the book or its author or series groups have changed.

See [the architecture decision on library writes and editor behavior](docs/decisions/0001-library-writes.md)
for the rationale and mobile workflow.

## Browse the catalog

Open `/opds` to choose Recently Added, By Title, By Author, By Series, or
By Rating. Empty categories are hidden. To open the alphabetical book
list directly, use `/opds/titles`.

Author, series, and rating lists show book counts. Co-authored books
appear under each author. Series follow volume order, with unnumbered
books last. Ratings use a five-star scale with half-star increments.

In KOReader, open the catalog menu and choose **Search**. Search matches
part of a title, author name, or series name across the entire library,
ignoring case.

## Edit EPUB metadata on a phone

Open `/manage/` on the same host as OPDS. Search by title, author or series,
then select a book to check the catalog's title, author order, series positions and sort names.
The values come from SQLite and can reflect spelling choices made during
import. PDF-only entries are omitted. OPDS contains no management links.

With JavaScript enabled, open **Edit metadata**. Clear the sort
title to use the display title.

- Use the arrows to reorder credits. **Remove** takes a credit off this book.
- Tap **Add author** or **Change** and type part of a display or sort name.
  Choose a match to reuse its exact spelling and sort name. The number after
  `#` identifies the catalog author. Check the example book and book count
  to distinguish people with similar names. Matches include PDF authors.
- If only this book uses an author, **Correct this author** keeps that
  identity. For a shared name, change either spelling and tap **Use new
  author** to create a separate entry for this book. Keeping both catalog
  spellings preserves the selected identity. Check for existing matches before
  creating a new one.
- For a new or corrected name, review the optional sort suggestion. It moves
  the last word first. Tap it to apply it, enter a different sort name or
  leave the sort field empty to use the display name.

### Series and volumes

Tap **Add series** or **Change**. Enter part of the display or sort name
and check the example book and usage count before selecting a match.
Choosing a match uses its catalog ID and both spellings. **Correct this
series** keeps the ID when only this book uses it. For a shared series,
change a spelling and tap **Use new series** to create a separate identity.

Edit **Volume** directly on the book. Leave it blank for an unnumbered
book or enter a nonnegative number using a period for decimals. Zero is a
numbered volume. **Remove** takes the book out of that series.

- EPUB 2 supports one series and stores a numeric volume. A separate series
  sort name stays in the catalog. Changing that sort name alone leaves
  the EPUB file untouched.
- EPUB 3 supports multiple series. Dotted volumes such as `1.1` and `1.10`
  keep their spelling. OPDS sorts by numeric value, then sort title for
  ties, with unnumbered books last.

### ISBN and Hardcover IDs

Enter one ISBN per line. Add a line to include another number, edit a
line to correct it or delete a line to remove it. Spaces and hyphens are
optional. Review shows each distinct number once. Check that each ISBN
belongs to this ebook edition.

The editor leaves the EPUB package identifier alone. If it supplied an
ISBN, you can keep or correct the number like any other. Saving an edited
ISBN list writes the selected numbers as supplementary identifiers.
Review blocks removal if it would discard linked metadata.

1. Under **Search Hardcover**, tap an ISBN or the displayed title and
   authors. The link opens a new tab and sends those terms to Hardcover.
   Changing the draft updates the links. No API token is needed.
2. Check the work and its authors. For a [numeric Hardcover book link](https://github.com/hardcoverapp/hardcover-docs/blob/main/src/content/docs/api/guides/LinkingById.mdx)
   like `/id/book/192946`, paste only `192946` into **Hardcover book ID**.
   A name in a `/books/…` URL is a slug. It cannot identify the numeric ID.
3. Browse the work's editions. Check language, format, publisher and ISBN.
   Copy the full edition link into **Paste Hardcover edition URL**.
   The browser fills **Hardcover edition ID** from links ending in
   `/books/…/editions/22212198` or `/id/edition/22212198`. Only the
   number goes to the server. You can also enter the number directly.
   Clearing the URL leaves the ID in place.
4. Use **Check book on Hardcover** and **Check edition on Hardcover** to
   open the pasted records. The editor checks numeric syntax only.
   Leave any unknown ID blank. You can save one ID at a time.

Clear an ID or ISBN field to remove its value. Review shows where each change goes.
ISBN changes update the EPUB and catalog. Hardcover IDs stay in SQLite
and changing them alone leaves the file untouched. Back up the catalog
to preserve those matches.

### Look up saved Hardcover IDs

For this single-operator service, create a [read-only catalog token](https://hardcover.app/account/api/keys/new?scope=read%3Acatalog%3Adata).
Check that only `read:catalog:data` is selected. Supply the token through
the server environment as `EBOOK_HARDCOVER_TOKEN` and restart the service.
The value can include the `Bearer` prefix. Keep it out of source control,
the image and the browser. Replace it at expiry. Without a token you can
still search the website and edit metadata manually.

Save at least one ID, then reopen **Edit metadata** and tap **Look up saved
IDs on Hardcover**. Save any changes to the IDs before another lookup.

| Saved match | Result |
| --- | --- |
| Book only | Work title, credits and series when available. No edition is assumed. |
| Edition only | Edition details and its parent work, including the book ID. |
| Both | The same edition lookup, with a check that its parent matches your saved book ID. A mismatch blocks the result. |

The server sends a single numeric ID to Hardcover per request. It never
searches by title, author or ISBN automatically. Check the contributor
roles, series text and edition format before using any values. A numeric
position may have lost trailing zeros. Missing fields can reflect incomplete
records. Lookup leaves the draft, EPUB and catalog unchanged, including
when an edition reveals a previously unknown book ID.

### Compare and select metadata

After lookup, compare the saved **Catalog** spelling with the embedded
**EPUB** values and the **Hardcover** record. An unavailable source or
missing value never clears a field. Nothing starts selected.

- Choose the display title and sort title separately. Subtitles are shown
  for reference. An edition title takes precedence over the work title.
- For each author or series, choose whether to add it or change a specific
  draft entry. Check contributor roles, especially when a role is missing.
  Added authors follow the existing credits in the order displayed. Use
  the arrows to adjust that order before review.
- Select **Include volume** to copy a decimal position supplied as text,
  or choose **Volume only** for an existing series. Changing a name alone
  preserves its volume. Check numeric-only positions, ranges and compilations
  manually before entering a volume.
- Check the exact product independently before selecting an ISBN. An ebook
  label alone cannot confirm the format. The editor offers checksum-valid
  numbers for ebook candidates and keeps existing ISBNs. Delete an incorrect
  number from the draft explicitly.

Tap **Apply selected to draft**. For each selected name, use the usual
local matches, sort suggestions and identity controls. **Cancel** skips
that name. Check the draft, then review and save as usual. Changing a
Hardcover ID or receiving an edit conflict clears the comparison. The
draft keeps changes already applied. Look up the current record again
before relying on those changes.

### Review and save

Tap **Review changes** to compare the draft with the catalog. Check the
proposed volumes and any matching-name warnings. **Save changes** updates
the catalog and embeds supported changes in the original EPUB version.
The inbox copy stays untouched. Keep backups for undo.

Drafts live in the open page. If an import makes a corrected author or series
shared after review, the editor keeps your draft and asks you to review again. Choose
an existing match or create a separate identity for this book.

If the connection drops, check the book in a new tab before retrying.
The editor never resubmits a save automatically. If the service stopped
during Save or reports a replacement error, follow the
[recovery instructions](#interrupted-epub-replacements).

Save checks the original file against the catalog digest and verifies the
replacement ZIP and its contents before publication. An unsupported or
ambiguous EPUB can fail these checks. Leave library files unchanged while
the service is running.

- Choose **System**, **Light** or **Dark** at the top of either page. System
  follows your device. The browser remembers your selection if local
  storage is available.
- Tap **A–Z** to jump to the letter index below the results. It uses the
  catalog sort title, so “The Hobbit” sorted as “Hobbit, The” appears under
  **H**. **#** groups numbers and symbols. **All** clears the letter filter
  and keeps your search. Use Previous and Next within long lists.
- The library and book pages show thumbnails from the covers saved during
  import. Missing or unreadable covers use a book icon. Thumbnails are
  generated on demand and cached privately in the browser for up to an hour.

## Run with Docker

SQLite is the catalog. The service creates `library.db` on first startup and
queries it for OPDS listings and downloads. Each book has a stable ID and one
acquisition link per available format. Downloads support HTTP range requests.
Loose files in the library are ignored. Use the inbox to add books.

The [Dockerfile](Dockerfile) sets `EBOOK_LIBRARY=/data/library`.

Build the image from the repository root and check that the operator has
already provisioned the volume on the Docker host. UID 10001 needs write
access to the library.

```sh
docker build --pull -t ebook-manager .
docker volume inspect ebook-library
```

To serve an existing catalog without an inbox, run the following.

```sh
docker run --rm -p 127.0.0.1:8080:8080 \
  -v ebook-library:/data/library ebook-manager
```

For automatic imports, see [direct EPUB imports](#import-epubs-directly) or [ACSM tickets](#import-acsm-tickets).
Run one instance at a time. Check the feed and inspect the volume from another terminal.
After startup, the volume should contain `library.db`.

```sh
curl -fsS http://127.0.0.1:8080/opds
docker run --rm -v ebook-library:/data/library:ro alpine ls -la /data/library
```

An empty library serves an empty feed at `/opds`. Mount the **directory** containing
the database read-write. SQLite creates the database and temporary
journal files there. See [Configuration](#configuration) for separate mounts.

If startup reports `unable to open database file (14)`, check the volume
name, mount path and permissions. For a dedicated **empty** named volume
owned by another user, stop the service and run the following once. Use
the actual volume name from `docker volume ls` (Compose can prefix it with
the project name). This example uses the image's default UID and GID and
refuses to change a nonempty volume.

```sh
volume=ebook-library
docker volume inspect "$volume" >/dev/null &&
  docker run --rm -v "$volume:/library" alpine sh -ec '
    test -z "$(ls -A /library)" || { echo "Volume is not empty" >&2; exit 1; }
    chown 10001:10001 /library
  '
```

Restart the service with the same volume. If you override the container
user, grant that UID and GID write access instead.

The service has no built-in authentication. Protect the entire host with
the same authenticated reverse proxy, including `/opds`, `/books/` and
`/manage/`. Keep the backend private so clients cannot bypass the proxy.
Search terms appear in URLs and may be recorded in browser history and
proxy logs.

The service assigns a [catalog UUID](internal/library/schema.sql)
when creating a library. It stays with the database across restarts and domain changes.

Back up the complete volume with the service stopped to keep the catalog,
files, covers and receipts together.

### Interrupted EPUB replacements

Use a filesystem that supports atomic same-directory rename and directory
sync. Save writes, verifies, syncs and closes a temporary sibling before
renaming it over the EPUB. The service then syncs the directory and commits
the SQLite transaction. Failure before rename leaves the original intact.

**If the service crashes during Save or reports that the EPUB was replaced
without a confirmed catalog update, stop the service.** The file may have
changed even if the catalog revision did not. Restarting cannot reconcile
the two. A mismatched book may be unavailable or served with stale metadata.

1. Locate the affected file in the stopped catalog. The book ID is the last
   component of the editor URL and appears in the service error log.
   Use a read-only SQLite client to inspect the corresponding row.

   ```sql
   SELECT book_id, relative_path, size_bytes, sha256
   FROM files WHERE format = 'EPUB';
   ```

2. Compare the file under the library root with its recorded byte count
   and SHA-256 using `wc -c` and `sha256sum`. Use the current `sha256` column.
   The original import digest stays unchanged after edits.
3. If the values disagree or you cannot confirm consistency, restore the
   library, catalog and covers together from a matching stopped backup
   before restarting. Changes since that backup will be lost.

Reserve `.epub-edit-*.tmp` in managed EPUB directories for the editor.
Startup removes abandoned temporary siblings on a best-effort basis and
logs cleanup failures. It never installs a leftover file.

### Upgrade to v5

New catalogs start at schema version 5. To upgrade an existing library,
keep the [last v4 source](https://github.com/bryanwweber/ebook-manager/tree/3c6db18540872919d66eaf0cee963992c6b3749e)
or its image available until you have verified the upgrade.

1. Run v4 first to upgrade versions 1–3 and complete any interrupted v4
   replacements. Stop it after recovery with no edits in progress.
2. Back up the stopped library, database and covers together.
3. Start v5. It refuses the upgrade if either `pending_epub_edits` or
   `epub_stages` contains rows. Use v4 to finish recovery before retrying.
   Never delete those rows by hand.
4. Verify the catalog and download a book. To roll back, stop v5 and
   restore the matching v4 backup before running v4.

The upgrade drops both empty tracking tables and sets `user_version` to 5
in one transaction. No reimport is needed.

The upgrade preserves book IDs, files and existing groups. New imports
reuse an author or series when exactly one name matches after Unicode
normalization, case folding and whitespace cleanup. The existing spelling
and sort name take precedence. If multiple groups match, the importer
creates a separate group and logs its ID for review.

## Import EPUBs directly

Drop a DRM-free `.epub` into the top level of the inbox. Direct imports work
offline without an activation directory. The same inbox can also receive
ACSM tickets when [activation is configured](#import-acsm-tickets).

```sh
mkdir -p ./data/inbox
docker run --rm -p 127.0.0.1:8080:8080 \
  -v "$PWD/data/inbox:/data/inbox:ro" \
  -v ebook-library:/data/library ebook-manager
```

The watcher accepts mixed-case extensions and waits for two matching scans.
It copies each EPUB unchanged into a library directory named for the file's
SHA-256 digest. Byte-identical books already in the catalog are skipped,
including copies of books imported from tickets. The inbox stays untouched.

Direct imports check the ZIP, package and reading order before publication.
The limits are 512 MiB per input, 1 GiB expanded and 65,536 ZIP entries.
IDPF and Adobe font obfuscation are supported. Encrypted content, Adobe
rights files and LCP licenses are rejected. Check the logs for failures.
Touch the file or restart the service to retry a corrected import.

## Import ACSM tickets

The Go service uses an existing device activation. Keep `activation.xml`,
`device.xml` and either binary `devicesalt` or Base64 text `devicesalt.b64`
together in a private directory outside the checkout. For text-only secrets,
mount the single-line Base64 value as `devicesalt.b64`. The service uses it
directly, ignoring trailing line endings. If both files exist, `devicesalt.b64`
takes precedence.

For a new activation, use the
[ACSM Input standalone registration tool](https://github.com/Leseratte10/acsm-calibre-plugin/tree/v0.1.1#standalone-version)
separately, starting in an empty private directory. Set `activation` to the absolute path of this
directory on the Docker host. Check [activation permissions](#troubleshooting-docker-activation-permissions)
before starting the container.

```sh
activation="$HOME/.config/ebook-manager/activation"
mkdir -p ./data/inbox
docker run --rm -p 127.0.0.1:8080:8080 \
  -v "$PWD/data/inbox:/data/inbox:ro" \
  -v ebook-library:/data/library \
  --mount "type=bind,src=$activation,dst=/run/ebook-manager/activation,readonly" \
  ebook-manager
```

Run one instance per inbox and activation. Ensure UID 10001 can read the
inbox and the three activation files. Mount the activation directory read-only.
The service caches distributor authorizations and license service certificates
in the library database for each user and device. It ignores any existing
cache entries in `activation.xml` and leaves the file unchanged.

Only allow trusted sources to write tickets, which specify where to send
fulfillment requests. HTTPS endpoints must have valid TLS certificates.

Drop an `.acsm` file in the inbox. The watcher also accepts `.ascm` and
uppercase extensions. It scans the top level on startup and every five
seconds, waiting for two matching observations before submitting a ticket.

- The download limit is 512 MiB for both EPUB and PDF. Oversized downloads
  leave no receipt.
- The inbox can be read-only. Each successful download goes into a library
  subdirectory named for the ticket's SHA-256 digest. Keeping that directory
  prevents another fulfillment after a restart or a ticket rename.
  The watcher registers the file, its SHA-256 and its embedded metadata in
  SQLite. If registration fails after the receipt was written, retrying the
  ticket completes registration without fulfilling it again.
- A failure leaves the input intact. Check the logs, correct the issue, then
  touch the ticket or restart the service to retry it.
- Before publishing a new book, the service automatically decrypts Adobe
  ADEPT EPUBs and EBX PDFs using the `privateLicenseKey` in `activation.xml`.
  The library receives one readable file. No Calibre installation, separate
  key export or extra mount is needed.
- If processing fails, the service discards the staged download and leaves
  no receipt. Check that the activation belongs to the account that fulfilled
  the ticket before retrying. A retry submits the ticket again.

The importer handles standard and hardened ADEPT keys and preserves EPUB
font obfuscation. Decrypted EPUB resources may total up to 1 GiB after
expansion. It does not handle PassHash credentials, password-protected
PDFs or other DRM systems.

### Embedded book metadata

New imports read metadata locally from the finished EPUB or PDF. This
step makes no network requests and leaves the book unchanged. Existing
catalog entries keep their original metadata.

- EPUBs use the package document referenced by `META-INF/container.xml`.
  The importer reads titles, ordered authors, sort names, languages,
  publication dates, descriptions, publishers, identifiers, series and
  positions, and embedded Calibre ratings. It copies declared JPEG, PNG
  or GIF covers to the configured cover directory.
- PDFs prefer XMP values and fill gaps from the document information
  dictionary and catalog. The page count comes from the PDF page tree.
  File creation dates are never used as publication dates.

Book listings display the title and authors. Missing sort names default to the displayed
names. If a title is unavailable, the file stem is used. Unreadable
metadata does not prevent registration. The importer limits each XML
document to 4 MiB and each cover to 12 MiB. It skips metadata extraction
for PDFs larger than 256 MiB because the PDF reader loads objects into
memory.

## Configuration

| Variable | Docker default | Local default |
| --- | --- | --- |
| `EBOOK_INBOX` | `/data/inbox` | `data/inbox` |
| `EBOOK_LIBRARY` | `/data/library` | `data/library` |
| `EBOOK_DATABASE` | `/data/library/library.db` | `data/library/library.db` |
| `EBOOK_COVERS` | `/data/library/covers` | `data/library/covers` |
| `EBOOK_ACTIVATION` | `/run/ebook-manager/activation` | `~/.config/ebook-manager/activation` |
| `EBOOK_HARDCOVER_TOKEN` | unset | unset |
| `EBOOK_POLL_SECONDS` | `5` | `5` |

The service reads these settings at startup. `EBOOK_LIBRARY` holds book files,
receipts and temporary downloads. Staging stays on the same filesystem as the
books for atomic publication. By default, the database and covers follow
`EBOOK_LIBRARY`. Set `EBOOK_DATABASE` to a file path and `EBOOK_COVERS` to a
directory to place either elsewhere. Empty settings use their defaults.
Relative paths start at the process working directory. A leading `~/`
expands using `HOME`. Use absolute container paths in Docker.

For example, use three pre-provisioned volumes writable by the container user.

```sh
docker run --rm -p 127.0.0.1:8080:8080 \
  -e EBOOK_LIBRARY=/data/books \
  -e EBOOK_DATABASE=/data/catalog/ebooks.sqlite \
  -e EBOOK_COVERS=/data/artwork \
  -v ebook-library:/data/books \
  -v ebook-catalog:/data/catalog \
  -v ebook-covers:/data/artwork \
  ebook-manager
```

Changing paths does not move existing data. Stop the service and move the
database and any SQLite sidecar files together before changing database
locations. A missing database starts an empty catalog. Move the contents
of the old cover directory into the new one. Keep the same book paths
relative to the library root. Back up all configured stores together.

The poll interval accepts positive fractional seconds. The HTTP listener
defaults to `:8080`. Pass `-listen 127.0.0.1:8080` to bind only to loopback
when running locally.

## Development

Use Go 1.27.5 as specified in `go.mod`. The tests use generated credentials
and a local test server. They require no activation or real tickets.

```sh
go mod download
go run . -listen 127.0.0.1:8080
```

Check the code and build a static executable with the following commands.

```sh
gofmt -l .
go mod tidy -diff
go vet ./...
go run github.com/securego/gosec/v2/cmd/gosec@v2.31.0 -quiet ./...
go test -race ./...
CGO_ENABLED=0 go build -trimpath -o ebook-manager .
```

CI runs the pinned gosec version with all default checks and fails on any
unsuppressed finding. Keep exceptions on the affected line with the rule ID
and rationale. Legacy ADEPT signatures and EBX PDF reading require the
algorithms specified by those formats. Keep queries fixed and bind values
using SQL parameters. The linter runs separately from the service dependencies.

GitHub Actions runs checks and builds the image on pushes and pull requests.
Successful pushes to `main` update `ghcr.io/bryanwweber/ebook-manager:latest`.
Successful Git tag pushes publish the tested image under the corresponding
tag. The `latest` tag is reserved for `main`. Pull requests never publish images.

### Compare fulfillment with ACSM Input

CI also runs the Go implementation and the standalone
[ACSM Input v0.1.1 release](https://github.com/Leseratte10/acsm-calibre-plugin/releases/tag/v0.1.1)
against the same local distributor. The test compares request order, vendor
selection, signed XML, success or failure, and the EPUB and PDF licenses
before decryption. It verifies the release ZIP's SHA-256 before loading the
plugin. Separate Go tests import encrypted fixtures through the same local
distributor and reopen the results to check the decrypted content.

To run this check locally, download `ACSM_Input_v0.1.1.zip` from the release
and use a disposable Python environment. Set the archive path to its absolute
location. Without `ACSM_INPUT_ZIP`, the regular Go suite skips this comparison.

```sh
python3 -m venv .venv
.venv/bin/python -m pip install --only-binary=:all: lxml==6.2.1 pycryptodome==4.8.0
PATH="$PWD/.venv/bin:$PATH" ACSM_INPUT_ZIP="$HOME/Downloads/ACSM_Input_v0.1.1.zip" \
  go test -race -count=1 -v -run '^TestPluginParity$' ./internal/adept
```

The production image includes neither Python nor the plugin.

## License

The combined service is distributed under version 3 of the
[GNU General Public License](LICENSE). The original Ebook Manager code
remains available under `GPL-3.0-or-later`.
The Go fulfillment code in `internal/adept` is a port of parts of
[ACSM Input v0.1.1](https://github.com/Leseratte10/acsm-calibre-plugin/tree/v0.1.1).
The ADEPT processing code adapts the EPUB and PDF handlers from
[DeDRM](https://github.com/noDRM/DeDRM_tools/tree/master/DeDRM_plugin)
under `GPL-3.0-only`.
See [NOTICE](NOTICE) for attribution and modification details.

Each image includes the license, notices and a source archive with the
Go modules used to build the executable. To copy them from a container
named `books`, run `docker cp books:/usr/share/doc/ebook-manager ./ebook-manager-docs`.

## Troubleshooting Docker activation permissions

If the container logs `fulfillment failed` for every ticket, check the
activation files on the host. Files with mode `0600` are readable only by
their owner. The container runs as UID `10001` and needs permission to
traverse the directory and read all three files.

On Linux, set `activation` to the host directory you mount at
`/run/ebook-manager/activation`. Use `setfacl` to grant UID `10001` access
while preserving file ownership. Adjust the example path to match your mount
and use `devicesalt.b64` in the last command if you store the salt as text.

```sh
activation="$HOME/.config/ebook-manager/activation"
setfacl -m u:10001:rx "$activation"
setfacl -m u:10001:r "$activation/activation.xml" "$activation/device.xml" "$activation/devicesalt"
```

Restart the container to retry the tickets already in the inbox.

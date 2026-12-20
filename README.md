# Ebook Manager

Point an OPDS reader at `http://localhost:8080/opds` to browse and download
EPUBs and PDFs. One Go process serves the library and watches an inbox for
ACSM tickets. The scratch image runs as UID and GID 10001. It includes
a static executable, a CA bundle for HTTPS, empty data directories,
and the [license notices and matching source](#license).

## Run with Docker

SQLite is the catalog. The service creates `library.db` on first startup and
queries it for OPDS listings and downloads. Each book has a stable ID and one
acquisition link per available format. Downloads support HTTP range requests.
Loose files in the library are ignored. Populate a new volume with the
[one-time Calibre import](#import-a-calibre-library) before starting the
service, or start empty and use the ACSM inbox.

The [Dockerfile](Dockerfile) sets `EBOOK_LIBRARY=/data/library`.

Build the image from the repository root and check that the operator has
already provisioned the volume on the Docker host. UID 10001 needs write
access to the library.

```sh
docker build --pull -t ebook-manager .
docker volume inspect ebook-library
```

To serve an existing catalog without an ACSM inbox, run the following.

```sh
docker run --rm -p 127.0.0.1:8080:8080 \
  -v ebook-library:/data/library ebook-manager
```

For automatic imports, use the [ACSM command](#import-acsm-tickets) instead.
Run one instance at a time. Check the feed and inspect the volume from another terminal.
After startup, the volume should contain `library.db`.

```sh
curl -fsS http://127.0.0.1:8080/opds
docker run --rm -v ebook-library:/data/library:ro alpine ls -la /data/library
```

An empty library serves an empty feed at `/opds`. No Calibre files or
pre-created database are required. Mount the **directory** containing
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

There is no built-in authentication. Use a trusted network or an
authenticated reverse proxy for remote readers. The feed uses root-relative links
(`/opds` and `/books/…`), so serve both paths on the same host.

The service and Calibre importer assign a [catalog UUID](internal/library/schema.sql)
when creating a library. It stays with the database across restarts and domain changes.

## Import a Calibre library

Run this once on the machine with the complete Calibre library, using this
checkout and Python 3.11 or newer. It uses only the standard library. In
Calibre, convert any books that have neither EPUB nor PDF. Close Calibre
and use the folder containing the updated `metadata.db`, covers and book
subdirectories. A database alone cannot supply the files.

Choose a new destination outside the source library with enough space
for the copies. Its parent directory must already exist.

```sh
source_dir="$HOME/Calibre Library"
python3 scripts/import_calibre.py --source "$source_dir" --destination ./export --dry-run
python3 scripts/import_calibre.py --source "$source_dir" --destination ./export
```

The dry run opens the source database read-only, checks for missing or empty
files and validates the metadata against the [schema](internal/library/schema.sql)
in memory. Fix any reported problems before proceeding. Other formats are
skipped. The full run verifies copies with SHA-256, checks SQLite integrity
and foreign keys, then publishes the completed directory. An existing
destination is never reused.

The export contains `library.db`, `books/<uuid>/book.epub` or `book.pdf`
(or both), and available `covers/<uuid>.jpg` files. It retains Calibre UUIDs,
sort fields, author order, series positions, descriptions, publishers, dates,
languages, identifiers, ratings and available page counts. It omits tags,
custom fields, annotations and reading state. Keep the original library
until you have verified the migration.

### Load the external volume

Use a **pre-provisioned, empty volume** with the service stopped. The following commands
run against the current Docker host. To target a remote Docker host over
SSH, set `DOCKER_HOST=ssh://user@server` in the environment first. The tar
stream passes through the Docker client, so the export stays on your local
machine. The helper containers are removed when they exit.

```bash
set -o pipefail
docker volume inspect ebook-library &&
docker run --rm -v ebook-library:/data/library alpine sh -ec '
  test -z "$(ls -A /data/library)"
  chown 10001:10001 /data/library
' && tar -C ./export -cf - . | docker run --rm -i --user 10001:10001 \
  -v ebook-library:/data/library alpine tar -xf - -C /data/library
```

Check that the copy succeeded before starting the service with the same
volume mounted at `/data/library`. If a transfer fails, use a fresh volume
for the retry. Back up the complete volume with the service stopped to keep
the catalog, files, covers and receipts together.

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
font obfuscation. It does not handle PassHash credentials, password-protected
PDFs or other DRM systems.

### Embedded book metadata

New ACSM imports read metadata locally from the finished EPUB or PDF. This
step makes no network requests and leaves the book unchanged. Existing
catalog entries and the one-time Calibre import keep their original metadata.

- EPUBs use the package document referenced by `META-INF/container.xml`.
  The importer reads titles, ordered authors, sort names, languages,
  publication dates, descriptions, publishers, identifiers, series and
  positions, and embedded Calibre ratings. It copies declared JPEG, PNG
  or GIF covers to the configured cover directory.
- PDFs prefer XMP values and fill gaps from the document information
  dictionary and catalog. The page count comes from the PDF page tree.
  File creation dates are never used as publication dates.

The OPDS feed displays the title and authors. The remaining fields are
stored for future browsing. Missing sort names default to the displayed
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
go test -race ./...
python3 -m unittest discover -s scripts
CGO_ENABLED=0 go build -trimpath -o ebook-manager .
```

GitHub Actions runs checks and builds the image on pushes and pull requests.
Only successful tag pushes publish the tested image to
`ghcr.io/bryanwweber/ebook-manager:<tag>`.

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

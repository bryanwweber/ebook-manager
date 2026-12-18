# Ebook Manager

Point an OPDS reader at `http://localhost:8080/opds` to browse and download
EPUBs and PDFs. One Go process serves the library and watches an inbox for
ACSM tickets. The scratch image runs as UID and GID 10001. It includes
a static executable, a CA bundle for HTTPS, empty data directories,
and the [license notices and matching source](#license).

## Run with Docker

Build the image and create the two data directories. The example runs as
your user so the service can write to the library.

```sh
docker build --pull -t ebook-manager .
mkdir -p data/inbox data/library
docker run --rm --user "$(id -u):$(id -g)" -p 127.0.0.1:8080:8080 \
  -v "$PWD/data/inbox:/data/inbox:ro" \
  -v "$PWD/data/library:/data/library" \
  ebook-manager
```

Put books directly in the library to use it without an activation.
The feed includes subdirectories, uses file names as titles and excludes
hidden paths and symlinks. Downloads support HTTP range requests.

There is no built-in authentication. Use a trusted network or an
authenticated reverse proxy for remote readers. Preserve the request's
Host header when proxying the catalog.

## Import ACSM tickets

The Go service uses an existing device activation. Keep `activation.xml`,
`device.xml` and `devicesalt` together in a private directory outside the
checkout. For a new activation, use the
[ACSM Input standalone registration tool](https://github.com/Leseratte10/acsm-calibre-plugin/tree/v0.1.1#standalone-version)
separately, starting in an empty private directory. Registration is no
longer part of the container.

```sh
activation="$HOME/.config/ebook-manager/activation"
docker run --rm --user "$(id -u):$(id -g)" -p 127.0.0.1:8080:8080 \
  -v "$PWD/data/inbox:/data/inbox:ro" \
  -v "$PWD/data/library:/data/library" \
  -v "$activation:/run/ebook-manager/activation" \
  ebook-manager
```

Run one instance per inbox and activation. The activation mount must be
writable so the service can cache distributor authorizations and certificates.
Only allow trusted sources to write tickets, which specify where to send
fulfillment requests. HTTPS endpoints must have valid TLS certificates.

Drop an `.acsm` file in the inbox. The watcher also accepts `.ascm` and
uppercase extensions. It scans the top level on startup and every five
seconds, waiting for two matching observations before submitting a ticket.

- The inbox can be read-only. Each successful download goes into a library
  subdirectory named for the ticket's SHA-256 digest. Keeping that directory
  prevents another fulfillment after a restart or a ticket rename.
- A failure leaves the input intact. Check the logs, correct the issue, then
  touch the ticket or restart the service to retry it.
- Before publishing a new book, the service automatically decrypts Adobe
  ADEPT EPUBs and EBX PDFs using the `privateLicenseKey` in `activation.xml`.
  The library receives one readable file. No Calibre installation, separate
  key export or extra mount is needed.
- If processing fails, the service discards the staged download and leaves
  no receipt. Check that the activation belongs to the account that fulfilled
  the ticket before retrying. A retry submits the ticket again.

This applies only to new ACSM imports. Existing receipt directories and books
added directly to the library are left alone. The importer handles standard
and hardened ADEPT keys and preserves EPUB font obfuscation. It does not
handle PassHash credentials, password-protected PDFs or other DRM systems.

When migrating from the Python service, reuse your existing library, inbox
and activation mounts. Book IDs and receipt directories are unchanged.
Fulfillment runs in Go, so remove any `EBOOK_PLUGIN` setting or plugin mount.

## Configuration

| Variable | Docker default | Local default |
| --- | --- | --- |
| `EBOOK_INBOX` | `/data/inbox` | `data/inbox` |
| `EBOOK_LIBRARY` | `/data/library` | `data/library` |
| `EBOOK_ACTIVATION` | `/run/ebook-manager/activation` | `~/.config/ebook-manager/activation` |
| `EBOOK_POLL_SECONDS` | `5` | `5` |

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

Python and the plugin are test dependencies only. The scratch image is unchanged.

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

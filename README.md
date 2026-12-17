# Ebook Manager

Point an OPDS reader at `http://localhost:8080/opds` to browse and download
EPUBs and PDFs. FastAPI serves the library while a single background worker
fulfills tickets with [ACSM Input v0.1.1](https://github.com/Leseratte10/acsm-calibre-plugin/releases/tag/v0.1.1).
The image includes the checksum-verified standalone plugin. Calibre is optional.

## Run with Docker

The distroless runtime uses Chainguard's Wolfi-based `glibc-dynamic` image
and uv-managed CPython 3.15. It includes no shell, uv or pip. Run Python
commands directly, as in the registration example below.

Build the image and create separate directories for incoming tickets, books
and private activation data. The examples run the container as your user so
it can write to these directories. The image defaults to UID and GID 10001.

```sh
docker build --pull -t ebook-manager .
mkdir -p data/inbox data/library
activation="$HOME/.config/ebook-manager/activation"
mkdir -p -m 700 "$activation"
```

For fulfillment, put your existing `activation.xml`, `device.xml` and
`devicesalt` in that private directory. To create a new activation, run the
[upstream registration script](https://github.com/Leseratte10/acsm-calibre-plugin/tree/v0.1.1#standalone-version)
once with an **empty** activation directory. It prompts for your account
details and writes the files into the mount.

```sh
docker run --rm -it --user "$(id -u):$(id -g)" \
  -v "$activation:/activation" -w /activation \
  ebook-manager python /opt/acsm/register_ByteBooks_account.py
```

Start one instance per inbox. Keep the activation mount writable so the
plugin can save distributor certificates. You can browse existing books
without an activation.

```sh
docker run --rm --user "$(id -u):$(id -g)" -p 127.0.0.1:8080:8080 \
  -v "$PWD/data/inbox:/data/inbox:ro" \
  -v "$PWD/data/library:/data/library" \
  -v "$activation:/run/ebook-manager/activation" \
  ebook-manager
```

The service has no built-in authentication. Use a trusted network or an
authenticated reverse proxy for remote readers. Only allow trusted sources
to write tickets, which tell the plugin where to send fulfillment requests.

## Import books

Drop an `.acsm` file into the inbox. The watcher also accepts `.ascm` and
uppercase extensions. It scans the top level on startup and every five seconds,
waiting for two matching observations before submitting a ticket.

- The inbox can be read-only. Each successful download goes into a library
  subdirectory named for the ticket's SHA-256 digest. Keeping that directory
  prevents another fulfillment after a restart or a ticket rename.
- A failure leaves the input intact. Check the logs, correct the issue, then
  touch the ticket or restart the service to retry it.
- You can also put EPUBs and PDFs directly in the library. The feed uses file
  names as titles and includes subdirectories. Hidden paths and symlinks are
  excluded. Fulfilled books retain their original rights and require a
  compatible, authorized reader.

## Configuration

Set these environment variables before starting the service.

| Variable | Docker default | Local default |
| --- | --- | --- |
| `EBOOK_INBOX` | `/data/inbox` | `data/inbox` |
| `EBOOK_LIBRARY` | `/data/library` | `data/library` |
| `EBOOK_ACTIVATION` | `/run/ebook-manager/activation` | `~/.config/ebook-manager/activation` |
| `EBOOK_PLUGIN` | `/opt/acsm` | `/opt/acsm` |
| `EBOOK_POLL_SECONDS` | `5` | `5` |

## Development

For local fulfillment, extract the entire upstream release ZIP outside the
checkout and set `EBOOK_PLUGIN` to the directory containing `fulfill.py`.

```sh
uv sync --locked
uv run uvicorn ebook_manager.app:app --port 8080
```

Run the same checks as CI and build the Python package with uv.

```sh
uv run ruff check .
uv run ruff format --check .
uv run ty check
uv run zizmor --offline .github/workflows
uv run pytest
uv build
```

GitHub Actions runs checks and builds the image on pushes and pull requests.
Only successful tag pushes publish the tested image to
`ghcr.io/bryanwweber/ebook-manager:<tag>`.

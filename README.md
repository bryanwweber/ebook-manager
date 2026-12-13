# Ebook Manager

Ebook Manager runs as a single native ingestion worker in a container on Hetzner.
Syncthing delivers ACSM, EPUB and PDF files to its inbox. The worker checks the
inbox at startup and every 60 seconds, stores original formats and JSON sidecars
under stable book IDs, and records progress in a private SQLite ledger. It
leaves synchronized sources in place to preserve the Android copy.

## Container deployment

Build with `docker build -t ebook-manager .`. The image entry point is
`ebook-manager` and its default command is `worker`. Use one replica, a
restart policy of `unless-stopped`, and a stop grace period of at least four
minutes so the current fulfillment can finish. Outbound HTTPS is needed for
fulfillment. The worker has no HTTP listener or Docker socket dependency.

Version tags such as `v0.2.0` publish an amd64/arm64 image to
`ghcr.io/bryanwweber/ebook-manager` after both architecture smoke checks pass.
Pin a published version in apps-deploy.

Production Compose and host paths belong in bryanwweber/apps-deploy.
Provision the following mounts before starting the service. The default
container identity is UID/GID 10001. The image includes [config.toml](config.toml)
at /etc/ebook-manager/config.toml, which can be overridden with a read-only mount.

| Container path | Access | Contents |
| --- | --- | --- |
| /data/inbox | Read-only | Syncthing folder, writable by the separate Syncthing service |
| /data/state | Read/write, mode 0700 | Job ledger, private staging and receipts |
| /data/library | Read/write | Native collection, separate from the existing Calibre mount |
| /opt/acsm/ACSM_Input_v0.1.1.zip | Read-only file | Complete pinned upstream release archive |
| /run/ebook-manager/activation | Private directory, mode 0700 | Persistent authorization state |

Mount the state, library and activation directories with ownership appropriate
for the worker. Share only the inbox with Syncthing. Keep the existing Calibre
endpoint available during migration. This worker does not yet serve OPDS or
perform retention-aware backup of native books.

## ACSM enrollment

Download the upstream v0.1.1 release ZIP. The worker verifies its SHA-256
digest and extracts it privately for each fulfillment. The image includes the
locked Python dependencies. Use a separate extracted copy for the release's
interactive ByteBooks registration procedure and provision activation.xml,
device.xml and devicesalt into the activation mount. Keep credentials outside
image layers, the synchronized folder, publication and ordinary backups.
[Upstream standalone instructions](https://github.com/Leseratte10/acsm-calibre-plugin/releases/tag/v0.1.1)

## Operation

Run these commands through the deployed service (shown as `ebook-manager`).

```sh
docker compose exec ebook-manager ebook-manager health
docker compose exec ebook-manager ebook-manager jobs list
docker compose exec ebook-manager ebook-manager review list
docker compose exec ebook-manager ebook-manager review apply JOB_ID --title TITLE --author AUTHOR
docker compose exec ebook-manager ebook-manager jobs retry JOB_ID
```

The ledger and confirmed output survive container replacement through the
persistent mounts. Check the account before explicitly retrying an uncertain
fulfillment. Unattended scans skip failed jobs. Acquisition defaults to unknown.
A PDF or conflicting edition can require review. New imports do not establish
reader authorization or return loans.

## Development and migration

Use `uv sync --locked --extra acsm`, `uv run --locked --extra acsm python -m
unittest discover -s tests -v` and `uv build`. The legacy Calibre CLI commands
remain available for migration with a separate config specifying `library.path`
and an environment providing Calibre. The native image only requires the
intake configuration. The packaged workflow guidance is available through
`ebook-manager guidelines`.

# Ebook Manager

Before working on metadata editing, read the [EPUB metadata roadmap](docs/roadmap.md).
Update it as milestones land or decisions change.

Use the Go version in go.mod. Run `go test -race ./...` and `go vet ./...`
for development. Build the static service with `CGO_ENABLED=0 go build -trimpath .`.

Keep site-specific paths and metadata conventions in the operator's configuration.
Keep activation and deployment credentials outside this repository and container image.

Follow the roadmap links to the relevant operator documentation and
[architecture decisions](docs/decisions/). Read the
[library writes decision](docs/decisions/0001-library-writes.md)
before changing imports, saves or downloads.

Prefer simple solutions for one operator running one service process
against a SQLite library of hundreds to a few thousand books, with
occasional metadata edits.

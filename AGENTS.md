# Ebook Manager

Before working on metadata editing, read the [EPUB metadata roadmap](docs/roadmap.md).
Update it as milestones land or decisions change.

Use the Go version in go.mod. Run `go test -race ./...` and `go vet ./...`
for development. Build the static service with `CGO_ENABLED=0 go build -trimpath .`.

Keep site-specific paths and metadata conventions in the operator's configuration.
Keep activation and deployment credentials outside this repository and container image.

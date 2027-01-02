# Ebook Manager

Before working on metadata editing, read the [EPUB metadata roadmap](docs/roadmap.md).
Update it as milestones land or decisions change.

Use the Go version in go.mod. Run `go test -race ./...` and `go vet ./...`
for development. Build the static service with `CGO_ENABLED=0 go build -trimpath .`.

Keep site-specific paths and metadata conventions in the operator's configuration.
Keep activation and deployment credentials outside this repository and container image.

## Pull request review

**Reviewer.** Before reviewing the diff, read `AGENTS.md` and the
[roadmap](docs/roadmap.md) on the PR branch. Follow their links to the
relevant operator documentation and [architecture decisions](docs/decisions/),
including the [library writes decision](docs/decisions/0001-library-writes.md)
for changes to imports, saves or downloads. Evaluate the change against
the current milestone and the tradeoffs recorded in those documents.

Assume one operator runs one service process against a
SQLite library of hundreds to a few thousand books, with occasional
metadata edits. Prefer simple solutions. Describe how a problem could
arise at this scale and what the operator would lose. Avoid recommending
extra machinery or exhaustive edge-case tests for unlikely failures.

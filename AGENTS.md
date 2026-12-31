# Ebook Manager

Before working on metadata editing, read the [EPUB metadata roadmap](docs/roadmap.md).
Update it as milestones land or decisions change.

Use the Go version in go.mod. Run `go test -race ./...` and `go vet ./...`
for development. Build the static service with `CGO_ENABLED=0 go build -trimpath .`.

Keep site-specific paths and metadata conventions in the operator's configuration.
Keep activation and deployment credentials outside this repository and container image.

## Pull request review

Skip both human and agent review requests for documentation-only pull
requests. For all other pull requests, follow the steps below.

### Notifications

Request review from bryanwweber when opening a ready pull request or when
marking a draft ready for review. No additional mention is needed.

### Agent review

For each implementation stage, ask a fresh high-reasoning reviewer to post
its findings directly on the pull request using the configured GitHub App.
Respond to each finding on GitHub, including the fix or the reason for
disagreeing. Leave approval and merging to humans.

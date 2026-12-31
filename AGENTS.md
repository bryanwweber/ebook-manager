# Ebook Manager

Before working on metadata editing, read the [EPUB metadata roadmap](docs/roadmap.md).
Update it as milestones land or decisions change.

Use the Go version in go.mod. Run `go test -race ./...` and `go vet ./...`
for development. Build the static service with `CGO_ENABLED=0 go build -trimpath .`.

Keep site-specific paths and metadata conventions in the operator's configuration.
Keep activation and deployment credentials outside this repository and container image.

## Pull request review

### Notifications

Always request review from bryanwweber when opening a ready pull request
or marking a draft ready for review, including documentation-only changes.
No additional mention is needed.

### Agent review

Skip agent review for documentation-only pull requests.

For each implementation stage, ask a fresh high-reasoning reviewer to post
its findings directly on the pull request using the configured GitHub App.
Respond to each finding on GitHub, including the fix or the reason for
disagreeing. Leave approval and merging to humans.

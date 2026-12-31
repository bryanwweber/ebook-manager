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

**Main agent.** For each implementation stage, push the branch and open
the pull request before starting agent review. If authorization to push
or open the PR is missing, ask for it and wait to start the reviewer.
Do not run a local agent review while waiting.

Once the PR is open, give a fresh high-reasoning reviewer the PR URL and
the guidance below. Ask it to post findings directly on that PR using
the configured GitHub App.

Reviewer suggestions are optional. Weigh the likely benefit of each change
against the complexity and maintenance cost it adds. Decline changes that
add little value, including extra tests for obscure variations of an
already covered case. Respond to each finding on GitHub with the fix or
the reason for declining it. Leave approval and merging to humans.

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

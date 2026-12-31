# 0001. Serialize library writes and keep drafts editable

**Status** — Accepted for the library. The mobile editor supports titles and ordered authors.

## Context

One operator runs one service process against a personal SQLite catalog of
hundreds to a few thousand books. Metadata corrections are infrequent and
apply to one book at a time. The operator may use several OPDS clients and
accepts waiting for imports and saves to take turns. Correct metadata,
consistent author and series groups, and safe recovery take priority over
write throughput.

## Decisions

### One access policy for the whole service

The same operator uses OPDS and the mobile editor. Serve both on one host
behind the same authenticated reverse proxy. Register `/manage/` alongside
`/opds` and `/books/` on every startup. A separate editor switch would add
configuration and test cases without separating users. Revisit access
control before sharing the library with other people.

### One writer per library

Share one [library handle](../../internal/library/database.go) across the
inbox and web handlers. Its cancellable writer lock covers a complete import,
save, or startup recovery. An import holds it from duplicate and receipt
checks through registration, including any ACSM network request. This keeps
a receipt retry from seeing a partially written sibling. SQLite transactions
alone cannot protect those filesystem operations.

Acquire the writer only for the operation. Reading a form, preparing a draft,
looking up suggestions and reviewing a preview do not reserve the library.
An import can introduce a matching author or make a series shared while a
form is open. [Revalidate the reviewed snapshot](../../internal/library/journal.go)
before committing, including the book revision, group identities and usage.
Keep this check even with a single operator and a single writer.

The lock is process-local. Revisit this decision before running multiple
service instances, allowing external writers or requiring concurrent edits.

### Keep readers independent

A [download](../../internal/library/download.go) holds a separate read lock
from catalog lookup through file open. Publication takes the corresponding
write lock for the catalog transaction. Existing readers finish on their open
file descriptors. New downloads of the affected file are withheld while its
replacement is pending. Other books remain available. Digest ETags let
range requests distinguish revisions saved within the same second.

### Preserve the EPUB and recover interrupted writes

Keep EPUB 2 and EPUB 3 in their original versions. Write supported changes
into the file and disclose catalog-only fields in the preview. Match ordered
authors by credit order and identity, and series by identity independently
of list order. Preserve EPUB 3 position text such as `1.10` separately from
numeric ordering. Reject ambiguous list replacements.

A single writer can still crash between filesystem and database operations.
Use a temporary sibling and the following durable records instead of keeping
a second permanent copy of each book. Restore originals from operator backups.

| State on restart | Action before serving or importing |
| --- | --- |
| Committed replacement in `pending_epub_edits` | Verify the catalog and file digests. Finish the rename if necessary, sync the directory and clear the journal entry. Never replay the metadata edit. |
| Uncommitted reservation in `epub_stages` | After finishing committed replacements, verify the current book, remove the reserved temporary file if present, sync the directory and clear the reservation. |
| Untracked temporary file | Leave it alone. A filename alone does not establish ownership. |

[Saving](../../internal/library/save.go) records the reservation before file
creation and syncs the verified replacement and its directory before commit.
The catalog transaction transfers responsibility to the publication journal.
[Recovery](../../internal/library/recovery.go) stops on unexpected state so
the operator can investigate without losing the remaining files.

## Mobile editor during imports

**An import blocks saving. The user can keep editing the draft.** Interactive
saves use `TrySaveEPUB` to acquire the writer immediately or return HTTP 423.
The blocking call remains available for internal use. The browser submits a
revision, title fields and an ordered list only when editing authors.
Omitting credits preserves the catalog list. An explicit empty list removes
all credits. Existing IDs carry both spellings. A correction retains the ID
only if the author belongs solely to this book. Always recheck this in the
library because an import can change usage after the page loads.

The server reconstructs the draft from the catalog
and returns a digest of the full normalized preview. On save it repeats the
preview and compares the digest before attempting the write. This keeps no
server-side drafts. The digest detects stale reviews and provides no access
control. The same proxy policy applies to reads and writes.

The following rules also apply as series editing is added.

- Show a persistent, accessible message near Save when an import is active.
  Suggested wording is “Import in progress. Keep editing and save
  when it finishes.” Disable Save and leave the fields and preview available.
- Treat displayed status as advisory. An import can start between loading
  the page and tapping Save. Have the server attempt to acquire the same
  writer immediately for interactive saves. If occupied, return a distinct
  busy result before staging or committing anything. Avoid a separate
  check followed by a blocking save. Only label the cause as an import
  when the server knows that it is one.
- Preserve the complete draft, including group selections, author order,
  sort names and exact volume text. Recheck availability when the page
  regains focus and offer a manual status refresh. Announce availability
  without moving focus. Require an explicit tap to save. Never queue or
  automatically replay a write.
- Revalidate on retry. If the reviewed data changed, show the differences
  alongside the draft and require a fresh review. If a request disconnected
  or publication may already have committed, check the saved revision and
  recovery state before offering another save. A busy response is the only
  one of these cases that guarantees the writer was never acquired.

### Acceptance checks for the editor

1. Open a draft during a slow import. Change the author order and enter
   `1.10`. Verify the busy message is announced and the draft survives
   backgrounding and returning to the same open page.
2. Start an import just before Save. Verify a prompt busy response, no
   staging record, no revision change and no automatic save after release.
3. Finish or fail the import. Refresh availability and explicitly retry.
   Verify a single save succeeds if the preview is current. Repeat with
   an import that makes a proposed author rename unsafe and require review.
4. Lose the connection after commit. Verify the editor checks the outcome
   and never applies the same edit a second time.

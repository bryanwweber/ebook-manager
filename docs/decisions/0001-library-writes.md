# 0001. Serialize library writes and keep drafts editable

**Status** — The [simplification plan](../roadmap.md#next-milestone--simplify-library-writes)
is underway. Stage 1 caps distributor downloads at the direct EPUB input
limit and preserves unchanged author identities. The v4 writer still uses
the journal and blocks saves during imports.

## Context

One operator runs one service process against a personal SQLite catalog of
hundreds to a few thousand books. Metadata corrections are infrequent and
apply to one book at a time. The operator may use several OPDS clients and
needs to save while a distributor is slow. A single writer can protect
local publication without serializing remote requests. The operator accepts
manual recovery from a consistent backup if a crash separates a file
replacement from its catalog update.

## Decisions that carry forward

### One access policy for the whole service

The same operator uses OPDS and the mobile editor. Serve both on one host
behind the same authenticated reverse proxy. Register `/manage/` alongside
`/opds` and `/books/` on every startup. A separate editor switch would add
configuration and test cases without separating users. Revisit access
control before sharing the library with other people.

### Preserve the EPUB and group identities

Omitted credits preserve the list. An explicit empty list clears it.
Reuse both spellings for an existing identity. Only correct an identity
in place if this book is its sole user. Keep the complete draft on conflict
and require a fresh review. Never automatically retry a disconnected save.

## Current v4 implementation

The writer covers the entire import, including fulfillment. Interactive
saves use `TrySaveEPUB` and return HTTP 423 on contention. The editor polls
import status and disables Save during imports. The server compares the
normalized preview digest on save and revalidates the snapshot at commit.

A save reserves a temporary sibling before creation. The catalog transaction
records a pending replacement before rename. Existing downloads finish on
open descriptors while new downloads of the pending file are withheld.
Startup completes committed replacements, then removes reserved stages.
It leaves untracked files alone and stops on unexpected state. See the
[operator recovery instructions](../../README.md#interrupted-epub-replacements).

## Planned changes

### Writer scope

Keep one process and one sequential inbox watcher. Check the ticket receipt
and activation, fulfill the request and finish decryption in a private work
directory outside the catalog writer. ADEPT cache queries use SQLite
independently. An existing receipt skips fulfillment. Read and register its
book under the writer so an edit cannot replace it mid-registration.

Serialize only local import publication with saves. Recheck receipt and
digest uniqueness, publish the finished directory and receipt together,
and commit registration. Preserve retry after a failed registration.
A save can wait briefly for local publication without import polling.
Drafting and review never take the lock. Revisit this design before adding
another process, watcher or external writer.

### In-place replacement

1. Under the writer, validate the reviewed revision and source digest.
   Prepare the replacement as a unique `.epub-edit-<uuid>.tmp` sibling,
   check the archive, sync the file and close it. Skip replacement for
   catalog-only changes.
2. Before rename, check the revision and affected group identities and
   usage inside the SQLite transaction. A newly shared group can invalidate
   a correction even when the book revision is unchanged. Reject conflicts
   with HTTP 409 and current book data.
3. Hold the publication write lock across rename, parent directory sync
   and database commit. Atomically rename the sibling over the book.
   After syncing the directory, update the book, author and series links,
   current SHA-256, size and metadata revision in that one transaction.
   Preserve the original import digest. Downloads hold the corresponding
   read lock from catalog lookup through file open. Existing readers finish
   on their original descriptors. Keep digest ETags for range requests.

Rename is atomic only for the file. Before rename, discard the temporary
file on failure and roll back. After rename, a failed directory sync, crash
or uncertain commit can leave new bytes under old catalog metadata. Report
known failures clearly. The operator must check both stores and restore
a matching backup if they disagree. A revision alone cannot prove success.

On startup, remove orphaned `.epub-edit-*.tmp` siblings in managed book
directories on a best-effort basis. Reserve this pattern for the editor.
Log cleanup failures and continue. Cleanup cannot reconcile a renamed
book with SQLite. Retire both tracking tables only after the
[v4 upgrade prerequisites](../../README.md#planned-upgrade-to-v5) are met.

### Acceptance checks for the editor

1. Save during a stalled fulfillment. Then let registration make a reviewed
   rename unsafe and verify the next save preserves the draft on conflict.
2. Fail a write, sync or close before rename. Verify unchanged bytes and
   catalog, no leftover sibling, and safe cleanup after simulated process
   death. Leave unrelated files alone.
3. Hold a download open across a save. Verify it finishes with the old
   bytes and a new request gets the new bytes, length and ETag.
4. Simulate failure between rename and commit on a disposable copy.
   Exercise backup restoration. Also disconnect after a successful commit
   and verify the editor never replays the write.

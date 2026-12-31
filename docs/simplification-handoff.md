# Ebook Manager Simplification Handoff

## Context

Ebook Manager is a single-user Go service deployed behind a Tailscale-only authenticated reverse proxy, storing hundreds to a few thousand books.

Core goals:
1. Fulfill ACSM tickets from an inbox folder.
2. Strip DRM and import fulfilled books (and DRM-free EPUBs) into the catalog.
3. Serve the catalog over OPDS to KOReader.
4. Provide limited in-place EPUB metadata editing via `/manage/`.

**Key design constraint (keep):** Metadata edits must continue to be written **in place into the EPUB file** (Option C), preserving metadata independent of external systems.

**Tolerance:** Breaking changes to internal packages and unused scaffolding are acceptable in the name of simplicity. Keep the existing deployed SQLite database working on upgrade (or explicitly document the reset/upgrade step; see Goal 4).

## Repository Conventions

- Go version: as specified in `go.mod` (`1.27.5`).
- Keep site-specific paths and metadata conventions in operator configuration.
- Keep activation and deployment credentials outside the repository and container image.
- Keep SQL queries fixed (no string formatting/concatenation); bind values with parameters.
- Update `docs/decisions/0001-library-writes.md` and `README.md` to reflect the simplified design.

## Goals & Work Items

### Goal 1: Simplify the in-place EPUB save path (Option C)

Replace the two-phase commit journal (`pending_epub_edits`), staging reservation table (`epub_stages`), and strict fail-closed startup recovery with a straightforward atomic replace:

1. Write the edited EPUB to a temporary sibling file (e.g. `.epub-edit-<uuid>.tmp`) in the same directory as the target.
2. `Sync()` and `Close()` the temp file.
3. Atomically `os.Rename` the temp file over the target EPUB (holding `db.publication.Lock()` across the rename + SQLite commit if needed to keep downloads consistent).
4. Sync the parent directory.
5. Update SQLite (`books`, `book_authors`, `book_series`, `files.sha256`, `files.size_bytes`, `metadata_revision`) in a single transaction.
6. Replace `RecoverEPUBEdits` with a simple best-effort startup sweep that deletes orphaned `.epub-edit-*.tmp` files in the library directory.

**Files to simplify or remove:**
- Remove `internal/library/stages.go` and `internal/library/stages_test.go`.
- Remove `internal/library/recovery.go` and `internal/library/recovery_test.go` (move any small helper like `syncDirectory` or `fingerprint` only if still needed).
- Collapse `internal/library/journal.go` into `internal/library/save.go` (keep `replaceAuthors` and `replaceSeries` only as needed).
- Remove `PublicationPending` / `ErrPublicationPending` handling from `internal/library/edit.go`, `edit.go`, `editor.go`, and `editor/library.html`.

**Success criteria:**
- Saving an edit writes a temp file, syncs it, atomically renames it over the original, and updates SQLite in one transaction.
- No `pending_epub_edits` or `epub_stages` tables are read or written at runtime.
- Orphaned `.epub-edit-*.tmp` files are cleaned up on startup.
- Concurrent/in-flight OPDS downloads finish cleanly with their open file descriptor.
- Failed writes before `os.Rename` leave the original EPUB and catalog row untouched and remove the temp file.

---

### Goal 2: Stop holding the global write lock during ACSM network I/O

In `inbox.go`, `importBook` currently acquires `db.writer` via `db.BeginImport` **before** calling `i.fulfill(...)`, holding the lock for up to 180 seconds while waiting on the distributor.

1. Move the receipt check, activation check, `i.fulfill(...)` network download, and DRM decryption **outside** `db.writer`.
   - Note: `adept.Fulfill` calls `db.ADEPTCache` (`adept_operators` and `adept_certificates`). Those tables are independent of catalog edits and already use standard SQLite queries.
2. Keep the inbox watcher single-threaded (as it already is).
3. Acquire `db.writer` only for the brief local publication step (moving the finished file/receipt into place, checking duplicates, and committing the SQLite transaction).
4. Once `db.writer` is no longer held across network I/O, remove the entire import-busy subsystem:
   - `TrySaveEPUB` and `ErrWriterBusy` (just use `SaveEPUB` directly, keeping `db.writer` for brief serialization).
   - `db.importing` atomic flag and `db.Importing()`.
   - `GET /manage/importing` route in `editor.go`.
   - `editor/status.js` polling, `focus`/`pageshow` listeners, disabled Save button logic, and `#activity` banner.
   - HTTP 423 handling in `edit.go` and `editor/edit.js`.

**Success criteria:**
- An edit save can complete while an ACSM fulfillment request is actively downloading in the background.
- `TrySaveEPUB`, `ErrWriterBusy`, `db.Importing`, `/manage/importing`, and `editor/status.js` are removed.
- No import-status polling requests occur in `/manage/`.
- Duplicate ticket receipts and duplicate SHA-256 digests are still prevented.

---

### Goal 3: Eliminate redundant full-file validation & re-parsing on save

Currently, a single save parses/reads the source EPUB 4+ times and the replacement 3+ times (`edit.go`, `saveEPUB`, `epub.Rewrite`, `metadata.StageEPUB`, `fingerprint` ×2, `queueEPUBEdit`).

1. Remove `internal/metadata/stage.go` and `internal/metadata/stage_test.go`. Trust `epub.Rewrite` (covered by targeted unit tests in `internal/epub`) instead of re-extracting and `reflect.DeepEqual`-ing the entire source and output metadata (including cover bytes) on every save.
2. Remove the duplicate `previewEdit` call and `reflect.DeepEqual` inside the commit transaction. Checking `metadata_revision` inside the transaction (plus checking `authors`/`series` group usage for shared-author renames) is sufficient to prevent stale overwrites.
3. Avoid redundant `fingerprint()` re-hashing of the source EPUB before rename; validate the hash/revision once when starting the save.
4. Keep `epub.Rewrite`'s output archive integrity check (opening the written ZIP to ensure it is readable and verifying payloads) only where it catches real corruption, and avoid hashing `dst` more than once.
5. In `edit.go`, simplify the review handshake if desired (the `metadata_revision` check already protects against stale tabs; the SHA-256 digest over the JSON-marshaled `EditPreview` can be removed or kept only if it simplifies the UI flow).
6. Fix the minor quirk in `internal/epub/rewrite.go`: calling `Rewrite` with an empty `Edit{}` currently falls into `p.setTitle("", "")` and fails with an empty-title error. Make it an explicit no-op or clear error.

**Success criteria:**
- A save reads/parses the source EPUB at most once (or twice if reading package XML separately from ZIP copy) and does not run `metadata.Extract` on the output EPUB or load cover bytes during edits.
- `internal/metadata/stage.go` and redundant `fingerprint` calls are gone.
- Stale edits (where `metadata_revision` changed since the page loaded) still return HTTP 409 Conflict with the current book data.

---

### Goal 4: Squash SQLite migrations into a single `schema.sql`

Now that the latest schema (v4) is deployed:

1. Merge `schema.sql`, `v2.sql`, and the inline v3/v4 migrations in `internal/library/database.go` into a single `internal/library/schema.sql`.
2. Omit the dropped tables (`pending_epub_edits`, `epub_stages`).
3. Keep all active tables and columns:
   - `catalog`
   - `books` (including `metadata_revision`)
   - `authors` (including `name_key`)
   - `book_authors`
   - `series` (including `name_key`)
   - `book_series` (including `position_text`)
   - `book_languages`
   - `identifiers`
   - `files` (including `original_sha256` and indexes)
   - `adept_operators`
   - `adept_certificates`
4. Decide on the upgrade path for the existing deployed v4 database:
   - Either add a minimal compatibility case (`case 4: DROP TABLE IF EXISTS pending_epub_edits; DROP TABLE IF EXISTS epub_stages; PRAGMA user_version = 5;` — or keep `user_version = 1` for fresh DBs and handle the deployed DB via a one-time SQL drop), **or** keep `user_version = 1` if resetting the catalog is acceptable. Call out the exact choice in the PR description / `README.md`.
5. Remove `internal/library/v2.sql` and `internal/library/migration_test.go`.

**Success criteria:**
- Fresh databases initialize directly from a single `schema.sql` with no multi-step migration chain.
- `internal/library/v2.sql` and `internal/library/migration_test.go` are removed.
- Existing deployed database behavior is clearly handled and documented.

---

### Goal 5: Clean up unused code and fix small bugs found in review

1. **Unbounded fulfilled download (`internal/adept/book.go`):**
   - `io.Copy(tmp, body)` in `download()` has no size limit. Cap it (e.g. `io.LimitReader(body, epub.MaxSize+1)` or a shared constant) and reject oversized downloads with a clear error, matching direct inbox EPUB imports.
2. **Author modal duplicate bug (`editor/authors.js`):**
   - `changed()` uses object reference equality (`a !== original[i]`). Opening **Change** on a shared author (`Count > 1`) and immediately clicking **Use new author** replaces the object with `ID: "0"` and submits a duplicate new author even if nothing changed.
   - Fix the comparison and/or button behavior so unchanged shared authors aren't silently duplicated.
3. **Unused/unwired code (remove unless keeping for imminent work):**
   - Remove unused `SaveEPUB` vs `TrySaveEPUB` split (collapse to one `SaveEPUB`).
   - Consider removing redundant `X-Editor: 1` check in `edit.go` (since `http.NewCrossOriginProtection()` already wraps the POST routes in `editor.go`), or document why both are kept.
4. **Optional small improvements (nice-to-have, keep minimal):**
   - Enable SQLite WAL mode (`_pragma=journal_mode(WAL)`) in `internal/library/database.go`.
   - Consider caching generated cover thumbnails on disk (or generating them at import time) so uncached `/manage/` page loads don't decode up to 25 full cover images serially.

**Success criteria:**
- Fulfilled downloads larger than the configured limit are rejected cleanly without filling disk.
- Clicking **Change** on a shared author without modifying it does not create a duplicate author.
- No dead or duplicated save APIs remain.

---

## Verification & Done Criteria

Before finishing, run all repository checks and confirm they pass:

```sh
gofmt -l .
go mod tidy -diff
go vet ./...
go run github.com/securego/gosec/v2/cmd/gosec@v2.31.0 -quiet -include=G201,G202,G701 ./...
go test -race ./...
CGO_ENABLED=0 go build -trimpath -o ebook-manager .
```

Also verify:
- [ ] Net production code (non-test Go + SQL + `editor/`) is significantly smaller and easier to follow.
- [ ] `docs/decisions/0001-library-writes.md` and `README.md` accurately describe the simplified save flow, removal of import-status polling, and schema version.
- [ ] All existing OPDS, inbox, ADEPT fulfillment/decryption, and metadata editing tests pass (updated for the removed journal/recovery/polling APIs).
- [ ] No untracked build artifacts (e.g. compiled `ebook-manager` binary) are left in the working tree.

## Out of Scope

- Changing ADEPT fulfillment or DRM-stripping logic (`internal/adept` other than the download size limit in `book.go`).
- Removing PDF support.
- Adding series editing UI.
- Changing OPDS feed format or authentication model.

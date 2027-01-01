# EPUB metadata editor roadmap

**Next step — edit identifiers in the [mobile editor](../README.md#edit-epub-metadata-on-a-phone).**
The [Hardcover plan](#hardcover-metadata) starts with manual matching.
The operator saves IDs before the service retrieves any metadata.
See the [identifier decision](decisions/0002-hardcover-identifiers.md).

## Goals and boundaries

- Prefer correctness over field coverage. Reject unsafe edits before
  replacing the original. Document failures that require a backup restore.
- Keep author and series groups consistent across the library. Offer existing
  identities with their exact display and sort spellings. Let the operator
  decide whether a similar name represents the same person or series.
- Design for a phone first. One operator edits one book at a time in a library
  of hundreds to a few thousand books. Keep changes small enough to review
  independently, even when a milestone needs several PRs.

Read the [operator instructions](../README.md) and the
[architecture decision on library writes](decisions/0001-library-writes.md)
before changing the save path. These constraints apply throughout.

- Serve management, OPDS and downloads behind the same authenticated reverse
  proxy. Management is always available. The service has no built-in login.
- Keep EPUB 2 and 3 in their original versions. Embed supported changes and
  identify catalog-only values in the preview. Keep package handling together
  in [internal/epub](../internal/epub) so it can be extracted later without
  maintaining a separate module today.
- Keep one permanent library copy. Write edits into the EPUB in place,
  leave the inbox untouched and rely on operator backups for undo.
- Preserve explicit review, draft contents and stale-edit protection.
  Never apply a draft automatically when an import finishes.

## Completed milestones

| Merged work | What a follow-up can reuse |
| --- | --- |
| [#4](https://github.com/bryanwweber/ebook-manager/pull/4) | Catalog identities, revisions, suggestions and read-only edit previews |
| [#6](https://github.com/bryanwweber/ebook-manager/pull/6)–[#11](https://github.com/bryanwweber/ebook-manager/pull/11) | Package inspection, targeted title, author and series edits, archive rewriting and round-trip verification |
| [#12](https://github.com/bryanwweber/ebook-manager/pull/12)–[#15](https://github.com/bryanwweber/ebook-manager/pull/15) | Publication journal, crash recovery, consistent downloads and serialized library writes |
| [#16](https://github.com/bryanwweber/ebook-manager/pull/16)–[#17](https://github.com/bryanwweber/ebook-manager/pull/17) | Mobile browsing, search, sort-title index, covers, themes and import status |
| [#18](https://github.com/bryanwweber/ebook-manager/pull/18) | Title and sort-title drafts, comparison, explicit save and conflict handling |
| [#19](https://github.com/bryanwweber/ebook-manager/pull/19) | Ordered author credits, existing-author suggestions, shared-name protection and optional family-name-first sort suggestions |

## Library write simplification

The [original review](simplification-handoff.md) motivated these four stages.
The [write decision](decisions/0001-library-writes.md) records the final
choices for manual recovery and the v4 upgrade.

### 1. Fix two independent bugs (implemented in [#22](https://github.com/bryanwweber/ebook-manager/pull/22))

- [Distributor downloads](../internal/adept/book.go) use the direct EPUB
  input limit (512 MiB). One extra byte detects overflow even without
  a Content-Length. Oversized responses leave a clear error, no temporary
  download and no receipt.
- The [author dialog](../editor/groups.js) compares credit values. On a shared
  credit, tap **Change** and **Use new author** without editing either
  spelling. Verify the original ID survives and the preview request omits
  `credits`. Repeat with a changed sort name and verify the preview submits
  a new author with ID `"0"`.
- If an import makes a reviewed correction shared, verify Save returns 409.
  Reopen **Change** and choose **Use new author**. The preserved correction
  should save as a separate identity without retyping either spelling.

### 2. Let saves proceed during fulfillment (implemented in [#23](https://github.com/bryanwweber/ebook-manager/pull/23))

The [inbox](../inbox.go) prepares books outside the writer and serializes
local publication with [cancellable saves](decisions/0001-library-writes.md#writer-scope).
The editor no longer polls import status or disables Save during imports.

- Hold a distributor response open and complete a save before releasing it.
  Return the original EPUB bytes and verify the catalog still has one file.
- Retry a receipt after failed registration. Verify one fulfillment per
  receipt and no duplicate catalog files.
- Verify no status requests occur on focus, page show or after 15 seconds.
  Confirm a newly shared author still forces review with the draft intact.

### 3. Reduce work per save (implemented in [#24](https://github.com/bryanwweber/ebook-manager/pull/24))

- [Save](../internal/library/save.go) reuses the inspected package and
  hashes the source and replacement once each. Cover decoding and full
  metadata extraction stay off the save path.
- [Rewrite](../internal/epub/rewrite.go) rejects empty or ambiguous edits,
  checks the output package identity and verifies ZIP payloads. Round-trip
  tests check unrelated entries, author order and exact series positions.
- The [write transaction](../internal/library/save.go) checks the revision,
  file and group state without recreating the preview. Keep the review
  digest. Verify that a stale tab receives HTTP 409 with current metadata
  and keeps its draft until the operator requests another review.
- Keep `X-Editor` because ordinary HTML forms cannot set it. Go’s
  cross-origin protection permits requests without either origin header
  (`Origin` or `Sec-Fetch-Site`).

### 4. In-place replacement and schema v5 (implemented in [#25](https://github.com/bryanwweber/ebook-manager/pull/25))

[Save](../internal/library/save.go) publishes a verified sibling under the
download lock and commits SQLite after directory sync. Startup removes
abandoned siblings. See [manual recovery](../README.md#interrupted-epub-replacements)
for failures after rename. The [v5 upgrade](../README.md#upgrade-to-v5)
requires a clean v4 catalog. [Upgrade tests](../internal/library/upgrade_test.go)
compare schemas, check populated data and refuse unfinished v4 work.

Production Go, SQL and editor code fell from 7,439 lines before stage 1
to 7,033 lines after stage 4, excluding tests and fixtures.

Defer SQLite WAL and persistent or import-time thumbnails until measurements
show contention or slow cover rendering on a full library page.

## Series and volumes (implemented in [#26](https://github.com/bryanwweber/ebook-manager/pull/26))

The [edit handler](../edit.go) accepts an optional series list. The
[shared controls](../editor/groups.js) offer display and sort name matches,
book counts and examples. The [review](../editor/edit.js) compares current
and proposed memberships and identifies catalog-only saves.
[Validation](../internal/library/edit.go) protects shared identities and
warns about matching spellings. The [series writer](../internal/epub/series.go)
preserves existing refinements by identity.

### Acceptance checks

- Save an EPUB 2 book with one series. Reject a second membership. Disclose
  that its separate series sort name is catalog-only. A change to that sort
  name alone must leave the EPUB bytes unchanged.
- Save an EPUB 3 book with multiple series in a different order in the
  package and catalog. Match by identity, independently of array order.
  Keep any existing Calibre mirror tied to the same series. Preserve
  unrelated collections and refuse ambiguous replacements.
- Test unnumbered, zero, `1.1` and `1.10`. Preserve the distinct EPUB 3
  spellings, including on unrelated edits and when an older catalog has
  only a numeric fallback. Reopen the saved EPUB and compare with the
  catalog and OPDS ordering.
- On a phone, combine a series correction with an author reorder. Have an
  import make the series shared between review and Save. Keep the draft, reject
  the stale review and verify the other book is unchanged.

See [save regression tests](../internal/library/save_test.go) and the
[publication acceptance checks](decisions/0001-library-writes.md#acceptance-checks-for-the-editor).

## Hardcover metadata

Implement these four stages in order. Follow the
[work and edition matching rules](decisions/0002-hardcover-identifiers.md)
and the [library write decision](decisions/0001-library-writes.md).

### 1. Edit identifiers and match manually

- Extend the existing draft, review, Save and conflict handling with exactly
  three editable identifiers. Support ISBN, Hardcover book ID (work) and
  Hardcover edition ID. Allow partial progress and explicit corrections
  or removal. Preserve omitted fields and unrelated identifiers.
- Offer a **Search Hardcover** link prefilled with the available ISBN or
  title and author. Open separately so the phone draft survives. Verify
  on the live site how to find and copy both IDs and document the steps.
  Let the operator paste the IDs and check the linked records. This stage
  needs no API token or automated lookup.
- Validate ISBN-10 and ISBN-13 checksums and positive numeric Hardcover IDs.
  Show where each change will be stored. Verify a provider-only save leaves
  the EPUB byte-for-byte intact. Test safe ISBN edits in EPUB 2 and 3,
  including a package identifier that must remain unchanged.

### 2. Retrieve the selected records

- Enable explicit lookup only with both saved Hardcover IDs and a configured
  credential. Require edits to those IDs to be saved first. Fetch only the
  requested records and verify that the edition belongs to that work.
- Show enough information to check the match, including format, language,
  publisher and release date when available. Keep retrieval read-only.
- Test mismatched IDs, missing records, partial responses, expired credentials,
  throttling and timeouts with fixtures. Keep manual editing available and
  preserve drafts. Check coverage on representative manually matched books.

### 3. Compare, select and save

- Show catalog values, embedded EPUB values and the Hardcover response
  side by side or stacked on a phone. Distinguish unavailable values from
  differences. Offer title, author credits, series, volume and verified
  EPUB ISBN corrections. Start with no fields selected.
- Apply only selected changes to the draft. Reuse local identity suggestions,
  spelling checks and separate sort suggestions. Preserve author order and
  exact volume text. Never infer a missing position or silently merge groups.
- Use the existing review and explicit Save to commit changes. Test mixed
  selections, stale drafts and changed IDs. Discard results for an old match.
  Confirm that lookup and selection alone leave both file and catalog intact.

### 4. Find books missing identifiers

Offer a local filter on the library page for editable books missing any of
the three IDs. Show which IDs are absent and link to the editor. Verify
partial matches appear and completed books leave the list after Save.
This view makes no provider requests. Library-wide inconsistency detection
is a separate future feature outside these four stages.

## Handoff

Run the [repository checks](../AGENTS.md). Exercise changed flows at phone
widths in light and dark mode using disposable library copies. Record
verification and unresolved decisions in the PR. Update the milestone
status and link the merged work here so the next agent can resume.

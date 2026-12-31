# EPUB metadata editor roadmap

**Next step — add series and volume editing to the mobile draft.** The EPUB
writer and catalog support already exist. The management interface through
[PR #19](https://github.com/bryanwweber/ebook-manager/pull/19) displays series
and saves title and author changes. External lookup follows series editing.

## Goals and boundaries

- Prefer correctness over field coverage. If an edit cannot preserve the book
  safely, explain the problem and leave the original intact.
- Keep author and series groups consistent across the library. Offer existing
  identities with their exact display and sort spellings. Let the operator
  decide whether a similar name represents the same person or series.
- Design for a phone first. One operator edits one book at a time in a library
  of hundreds to a few thousand books. Keep changes small enough to review
  independently, even when a milestone needs several PRs.

Read the [operator instructions](../README.md) and the
[architecture decision on library writes](decisions/0001-library-writes.md)
before changing the save path. The following decisions apply to both remaining
milestones.

- Serve management, OPDS and downloads behind the same authenticated reverse
  proxy. Management is always available. The service has no built-in login.
- Keep EPUB 2 and 3 in their original versions. Embed supported changes and
  identify catalog-only values in the preview. Keep package handling together
  in [internal/epub](../internal/epub) so it can be extracted later without
  maintaining a separate module today.
- Keep a single permanent library copy. Use the existing verified temporary
  replacement, journal and startup recovery. Leave the inbox untouched.
  The operator relies on backups for undo.
- Allow drafts, suggestions and reviews during imports. Disable Save during an
  import, retain the draft on contention and require an explicit retry.
  Revalidate the reviewed snapshot before publication. Check the revision
  and pending publication together after an uncertain outcome.

## Completed milestones

| Merged work | What a follow-up can reuse |
| --- | --- |
| [#4](https://github.com/bryanwweber/ebook-manager/pull/4) | Catalog identities, revisions, suggestions and read-only edit previews |
| [#6](https://github.com/bryanwweber/ebook-manager/pull/6)–[#11](https://github.com/bryanwweber/ebook-manager/pull/11) | Package inspection, targeted title, author and series edits, archive rewriting and round-trip verification |
| [#12](https://github.com/bryanwweber/ebook-manager/pull/12)–[#15](https://github.com/bryanwweber/ebook-manager/pull/15) | Publication journal, crash recovery, consistent downloads and serialized library writes |
| [#16](https://github.com/bryanwweber/ebook-manager/pull/16)–[#17](https://github.com/bryanwweber/ebook-manager/pull/17) | Mobile browsing, search, sort-title index, covers, themes and import status |
| [#18](https://github.com/bryanwweber/ebook-manager/pull/18) | Title and sort-title drafts, comparison, explicit save and conflict handling |
| [#19](https://github.com/bryanwweber/ebook-manager/pull/19) | Ordered author credits, existing-author suggestions, shared-name protection and optional family-name-first sort suggestions |

## Next milestone — series and volumes

Start with [the edit handler](../edit.go), [author controls](../editor/authors.js)
and [mobile review](../editor/edit.js). Reuse the existing
[series selections and validation](../internal/library/edit.go),
[catalog suggestions](../internal/library/suggestions.go) and
[series writer](../internal/epub/series.go).

1. Accept series membership, display name, sort name and volume text in the
   existing draft. Omitted series must preserve all memberships. Require an
   explicit empty list to clear them. Include the normalized result and
   warnings in the review, and refresh current values on a conflict.
2. Offer matches by display or sort name, including usage counts and example
   books. Reuse a selected ID and both spellings. Allow corrections in place
   only for a series used solely by this book. For shared groups, offer an
   existing match or a separate identity. Warn about matching names in the
   catalog and within the draft.
3. Show current and proposed memberships on mobile. Keep volume input as
   text through submission and review. Reuse `VolumePosition` for validation.
   Show exactly what will be embedded and what stays in the catalog.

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
- On a phone, combine a series correction with an author reorder. Start an
  import before Save, then make the series shared. Keep the draft, reject
  the stale review and verify the other book is unchanged.

See [save regression tests](../internal/library/save_test.go) and the
[import and recovery acceptance checks](decisions/0001-library-writes.md#acceptance-checks-for-the-editor).

## Following milestone — external metadata lookup

Let the operator look up one book and select individual fields to copy into
the draft. **Provider selection is open.** Before integrating a provider,
confirm its coverage, terms, credentials and which query data may be sent.
Keep credentials outside the repository and image.

A suggested first increment is an explicit lookup by an available book
identifier, with title and author search as a fallback. Show the source and
enough edition details to distinguish candidates. Preserve uncertainty when
a provider cannot supply precise volume text or ordered credits.

### Acceptance checks

- Show multiple plausible editions without silently choosing one. Start
  with no fields selected. Applying a selection changes only those draft
  fields and leaves the file and catalog untouched until review and Save.
- Use the same local group suggestions and identity checks for imported
  values. Preserve display names and offer sort suggestions separately.
  Never silently merge groups, reorder authors or infer a missing volume.
- Test no matches, incomplete results, timeout and provider failure with
  deterministic fixtures. Preserve the draft and keep manual editing usable.

## Handoff

Run the [repository checks](../AGENTS.md). Exercise changed flows at phone
widths in light and dark mode using disposable library copies. Record
verification and unresolved decisions in the PR. Update the milestone
status and link the merged work here so the next agent can resume.

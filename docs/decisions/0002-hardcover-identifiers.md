# 0002. Match Hardcover works and editions manually

**Status** — Accepted for the [four-stage roadmap](../roadmap.md#hardcover-metadata).

## Context

An EPUB can have incomplete credits, inconsistent spellings or an ISBN
for a different product. A work can belong to several series and have
print, audio and digital editions. Even two ebooks can have different
[ISBNs](https://www.isbn-international.org/content/guidelines-assignment-e-books/26).
A correct work match alone cannot establish which ISBN belongs in this file.

## Matching and storage

The operator matches a work, an edition or both on Hardcover and pastes
the corresponding numeric IDs into the editor. Provide [stable links](https://github.com/hardcoverapp/hardcover-docs/blob/main/src/content/docs/api/guides/LinkingById.mdx)
to check each entry. Never assume a URL slug is an ID.

| Field | Meaning | Destination |
| --- | --- | --- |
| ISBN | Publication product verified for this EPUB | Catalog and EPUB where safe |
| Hardcover book ID | Work across editions | Catalog only |
| Hardcover edition ID | Specific edition of that work | Catalog only |

A checksum validates ISBN syntax only. Require the operator to check the
product before adopting an ISBN. Never offer a print or audio ISBN for an
EPUB. A generic ebook label alone cannot establish an exact match. Leave
the edition ID blank when uncertain. Save known values independently.

Embed supported standard metadata wherever safe. Preserve the package
unique identifier, its target and unrelated metadata. Treat the editable
ISBN list as supplementary. A number supplied by the package identifier
can appear again as a supplementary ISBN. Clearing the list needs no
record of earlier removals.
Never add service-specific data to the EPUB. A new import from the file
alone will therefore lack the catalog's Hardcover links.

## Search and retrieval

Opening the search link sends the visible search terms to Hardcover in
the operator's browser. Prefer ISBN when available and allow title and
author search when the ISBN is absent or suspect. Keep local paths,
catalog IDs and file contents private. Imports and browsing stay offline
with respect to Hardcover.

Either saved ID enables a manual lookup. A book ID alone is useful when
the exact edition is missing. Fetch only the work in that case. With an
edition ID, fetch the edition and its parent work together. If both IDs
are saved, verify the parent matches the saved book before displaying the
result. Never fill a missing ID automatically or fall back to an API
search by ISBN, title or author.

Keep a read-only catalog token in operator configuration outside
the repository, image and browser. Follow the [API usage and rate limits](https://github.com/hardcoverapp/hardcover-docs/blob/main/src/content/docs/api/Getting-Started.mdx).
No reading history, reviews or account data are needed.

## Reconciliation

Use the work for series memberships and the edition for title, ISBN and
edition-specific credits. Show contributor roles and any uncertainty about
order. Check [series position text](https://github.com/hardcoverapp/hardcover-docs/blob/main/src/content/docs/api/GraphQL/Schemas/BookSeries.mdx)
before proposing a volume. A numeric 1.1 cannot establish the spelling
1.10, and a compilation may span several positions.

Keep the main title separate from subtitles and series decorations. For
example, offer “Leviathan Wakes” as the title and “The Expanse” with
volume 1 as structured metadata. Preserve genuine subtitle information.
Require an explicit copy or manual edit to adopt provider text. Review
local catalog and embedded corrections together before saving.
The local catalog supplies established author and series spellings.
The operator decides which differences to accept for each book.

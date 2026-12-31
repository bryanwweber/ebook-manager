-- Frozen schema from the v4 migration chain.
CREATE TABLE catalog (
    singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
    id TEXT NOT NULL
);

CREATE TABLE books (
    id TEXT PRIMARY KEY NOT NULL,
    title TEXT NOT NULL,
    title_sort TEXT NOT NULL,
    description TEXT,
    publisher TEXT,
    publication_date TEXT,
    date_added TEXT NOT NULL,
    last_modified TEXT NOT NULL,
    rating INTEGER CHECK (rating BETWEEN 0 AND 10),
    page_count INTEGER CHECK (page_count > 0),
    cover_path TEXT
, metadata_revision INTEGER NOT NULL DEFAULT 0 CHECK (metadata_revision >= 0));

CREATE TABLE authors (
    id INTEGER PRIMARY KEY,
    name TEXT NOT NULL,
    sort_name TEXT NOT NULL
, name_key TEXT NOT NULL DEFAULT '');

CREATE TABLE book_authors (
    book_id TEXT NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    author_id INTEGER NOT NULL REFERENCES authors(id),
    position INTEGER NOT NULL CHECK (position >= 0),
    PRIMARY KEY (book_id, author_id),
    UNIQUE (book_id, position)
);

CREATE TABLE series (
    id INTEGER PRIMARY KEY,
    name TEXT NOT NULL,
    sort_name TEXT NOT NULL
, name_key TEXT NOT NULL DEFAULT '');

CREATE TABLE book_series (
    book_id TEXT NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    series_id INTEGER NOT NULL REFERENCES series(id),
    position REAL, position_text TEXT,
    PRIMARY KEY (book_id, series_id)
);

CREATE TABLE book_languages (
    book_id TEXT NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    language TEXT NOT NULL,
    PRIMARY KEY (book_id, language)
);

CREATE TABLE identifiers (
    book_id TEXT NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    type TEXT NOT NULL,
    value TEXT NOT NULL,
    PRIMARY KEY (book_id, type, value)
);

CREATE TABLE adept_operators (
    user_id TEXT NOT NULL,
    device_id TEXT NOT NULL,
    operator_url TEXT NOT NULL,
    PRIMARY KEY (user_id, device_id, operator_url)
) WITHOUT ROWID;

CREATE TABLE adept_certificates (
    user_id TEXT NOT NULL,
    device_id TEXT NOT NULL,
    license_url TEXT NOT NULL,
    certificate TEXT NOT NULL CHECK (length(certificate) > 0),
    PRIMARY KEY (user_id, device_id, license_url)
) WITHOUT ROWID;

CREATE INDEX books_title_sort ON books(title_sort);

CREATE INDEX books_date_added ON books(date_added DESC);

CREATE INDEX authors_sort ON authors(sort_name);

CREATE INDEX series_sort ON series(sort_name);

CREATE INDEX books_by_author ON book_authors(author_id);

CREATE INDEX books_by_series ON book_series(series_id, position);

CREATE INDEX identifiers_lookup ON identifiers(type, value);

CREATE INDEX authors_name_key ON authors(name_key);

CREATE INDEX series_name_key ON series(name_key);

CREATE TABLE "files" (
    id TEXT PRIMARY KEY NOT NULL,
    book_id TEXT NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    format TEXT NOT NULL CHECK (format IN ('EPUB', 'PDF')),
    relative_path TEXT NOT NULL UNIQUE,
    size_bytes INTEGER NOT NULL CHECK (size_bytes > 0),
    sha256 TEXT NOT NULL CHECK (length(sha256) = 64),
    original_sha256 TEXT NOT NULL CHECK (length(original_sha256) = 64),
    UNIQUE (book_id, format)
);

CREATE INDEX files_sha256 ON files(sha256);

CREATE INDEX files_original_sha256 ON files(original_sha256);

CREATE TRIGGER preserve_import_digest BEFORE UPDATE OF original_sha256 ON files
WHEN NEW.original_sha256 != OLD.original_sha256
BEGIN
    SELECT RAISE(ABORT, 'cannot change original file digest');
END;

CREATE TABLE pending_epub_edits (
    operation_id TEXT PRIMARY KEY NOT NULL,
    book_id TEXT NOT NULL REFERENCES books(id),
    file_id TEXT NOT NULL UNIQUE REFERENCES files(id),
    expected_revision INTEGER NOT NULL CHECK (expected_revision >= 0),
    relative_path TEXT NOT NULL,
    previous_sha256 TEXT NOT NULL CHECK (length(previous_sha256) = 64),
    previous_size INTEGER NOT NULL CHECK (previous_size > 0),
    replacement_sha256 TEXT NOT NULL CHECK (length(replacement_sha256) = 64),
    replacement_size INTEGER NOT NULL CHECK (replacement_size > 0),
    created_at TEXT NOT NULL
);

CREATE TABLE epub_stages (operation_id TEXT PRIMARY KEY NOT NULL,file_id TEXT NOT NULL REFERENCES files(id),relative_path TEXT NOT NULL);
PRAGMA user_version = 4;

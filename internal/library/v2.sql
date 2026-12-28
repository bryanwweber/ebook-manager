-- Both new and existing catalogs go through the same v1 -> v2 migration.
ALTER TABLE books ADD COLUMN metadata_revision INTEGER NOT NULL DEFAULT 0 CHECK (metadata_revision >= 0);
ALTER TABLE authors ADD COLUMN name_key TEXT NOT NULL DEFAULT '';
ALTER TABLE series ADD COLUMN name_key TEXT NOT NULL DEFAULT '';
CREATE INDEX authors_name_key ON authors(name_key);
CREATE INDEX series_name_key ON series(name_key);

-- Rebuild to make the import digest mandatory without a placeholder default.
CREATE TABLE files_v2 (
    id TEXT PRIMARY KEY NOT NULL,
    book_id TEXT NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    format TEXT NOT NULL CHECK (format IN ('EPUB', 'PDF')),
    relative_path TEXT NOT NULL UNIQUE,
    size_bytes INTEGER NOT NULL CHECK (size_bytes > 0),
    sha256 TEXT NOT NULL CHECK (length(sha256) = 64),
    original_sha256 TEXT NOT NULL CHECK (length(original_sha256) = 64),
    UNIQUE (book_id, format)
);
INSERT INTO files_v2 SELECT id,book_id,format,relative_path,size_bytes,sha256,sha256 FROM files;
DROP TABLE files;
ALTER TABLE files_v2 RENAME TO files;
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
PRAGMA user_version = 2;

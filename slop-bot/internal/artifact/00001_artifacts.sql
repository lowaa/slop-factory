-- +goose Up
-- A NULL digest reserves quota while the bytes are in flight. Future user
-- attachments can reference objects independently of worker publications.
CREATE TABLE objects (
    id TEXT PRIMARY KEY NOT NULL,
    size INTEGER NOT NULL CHECK (size >= 0),
    sha256 TEXT
);

CREATE TABLE revisions (
    id TEXT PRIMARY KEY NOT NULL REFERENCES objects(id),
    series TEXT NOT NULL,
    revision INTEGER NOT NULL CHECK (revision > 0),
    ticket TEXT NOT NULL,
    repo TEXT NOT NULL,
    agent TEXT NOT NULL,
    title TEXT NOT NULL,
    created_ms INTEGER NOT NULL,
    UNIQUE (ticket, repo, title, revision),
    UNIQUE (series, revision)
);

-- +goose Down
DROP TABLE revisions;
DROP TABLE objects;

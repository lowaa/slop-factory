-- +goose Up
-- Inputs are private until explicitly linked. Equal filenames are unrelated.
CREATE TABLE attachments (
    id TEXT PRIMARY KEY NOT NULL REFERENCES objects(id),
    name TEXT NOT NULL,
    created_ms INTEGER NOT NULL
);

-- +goose Down
DROP TABLE attachments;

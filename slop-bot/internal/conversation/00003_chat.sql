-- +goose Up
ALTER TABLE messages ADD COLUMN action TEXT NOT NULL DEFAULT '';
ALTER TABLE messages ADD COLUMN turn_id INTEGER NOT NULL DEFAULT 0;

-- A creation retry must still match after edits to title and settings.
CREATE TABLE chat_creations (
    request_id TEXT PRIMARY KEY,
    fingerprint TEXT NOT NULL,
    conversation_id INTEGER NOT NULL REFERENCES conversations(id) ON DELETE CASCADE
);

-- +goose Down
DROP TABLE chat_creations;
ALTER TABLE messages DROP COLUMN turn_id;
ALTER TABLE messages DROP COLUMN action;

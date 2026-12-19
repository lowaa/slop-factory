-- +goose Up
ALTER TABLE messages ADD COLUMN artifacts TEXT NOT NULL DEFAULT '[]'
    CHECK (json_type(artifacts) = 'array');

-- +goose Down
ALTER TABLE messages DROP COLUMN artifacts;

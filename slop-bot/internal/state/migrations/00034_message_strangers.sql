-- +goose Up
-- Whether a message quotes words from GitHub whose author isn't one whose
-- words are passed to agents (config.PassesGitHubWords). The user's own
-- assistant reads the inbox, so it is told so apart from the text.
ALTER TABLE messages ADD COLUMN quotes_strangers INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE messages DROP COLUMN quotes_strangers;

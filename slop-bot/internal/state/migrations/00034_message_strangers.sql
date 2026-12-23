-- +goose Up
-- Whether a message quotes words from GitHub whose author isn't one whose
-- words are passed to agents (config.PassesGitHubWords). The user's own
-- assistant reads the inbox, so it is told so apart from the text.
ALTER TABLE messages ADD COLUMN quotes_strangers INTEGER NOT NULL DEFAULT 0;

-- A GitHub watch note from before this quotes words whose author it didn't
-- weigh: taken for a stranger's, as nobody can tell now.
UPDATE messages SET quotes_strangers = 1
WHERE kind = 'system' AND sender = 'user' AND recipient = 'user'
    AND body LIKE 'On GitHub, %' AND instr(body, char(10) || '> ') > 0;

-- +goose Down
ALTER TABLE messages DROP COLUMN quotes_strangers;

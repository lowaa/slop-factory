-- +goose Up

-- A queued message can move to another agent and outlive its question.
-- Keep the original target until the message itself is pruned.
CREATE TABLE message_receipts (
    request_id TEXT PRIMARY KEY NOT NULL CHECK (request_id <> ''),
    agent_id TEXT NOT NULL,
    ask_id INTEGER NOT NULL CHECK (ask_id >= 0),
    body_hash BLOB NOT NULL,
    message_id INTEGER NOT NULL UNIQUE REFERENCES messages(id) ON DELETE CASCADE
);

-- +goose Down

DROP TABLE message_receipts;

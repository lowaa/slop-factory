-- +goose Up
-- Times are UTC Unix nanoseconds. Never recycle a cursor after expiry.
CREATE TABLE conversations (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    scope TEXT NOT NULL,
    target TEXT NOT NULL,
    title TEXT NOT NULL,
    settings TEXT NOT NULL CHECK (json_valid(settings)),
    native_id TEXT NOT NULL DEFAULT '',
    pinned INTEGER NOT NULL DEFAULT 0,
    archived INTEGER NOT NULL DEFAULT 0,
    live INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL,
    activity INTEGER NOT NULL,
    CHECK ((scope = 'global' AND target = '') OR
           (scope IN ('repository','ticket') AND target <> ''))
);
CREATE INDEX by_scope ON conversations(scope, target, archived, id);

CREATE TABLE messages (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    conversation_id INTEGER NOT NULL REFERENCES conversations(id),
    request_id TEXT NOT NULL,
    role TEXT NOT NULL,
    body TEXT NOT NULL,
    sent_at INTEGER NOT NULL,
    UNIQUE (conversation_id, request_id)
);
CREATE INDEX history ON messages(conversation_id, id);

-- +goose Down
DROP TABLE messages;
DROP TABLE conversations;

-- +goose Up
CREATE TABLE decision_receipts (
    request_id TEXT PRIMARY KEY NOT NULL,
    digest BLOB NOT NULL,
    created_at INTEGER NOT NULL,
    ticket_id TEXT NOT NULL,
    agent_id TEXT NOT NULL,
    outcome TEXT NOT NULL CHECK (outcome IN ('pending', 'confirmed', 'stale'))
);

CREATE INDEX decisions_ticket ON decision_receipts(ticket_id, created_at);

-- +goose Down
DROP TABLE decision_receipts;

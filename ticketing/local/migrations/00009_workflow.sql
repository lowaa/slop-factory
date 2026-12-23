-- +goose Up

-- The ticket's workflow chart: stage, context and direct parent/epic links.
-- OpenChildren is deliberately not stored: it is read from the tickets table
-- in the same transaction as every change, so a stale list cannot decide a
-- transition.
CREATE TABLE workflows (
  ticket_id INTEGER PRIMARY KEY REFERENCES tickets (id) ON DELETE CASCADE,
  kind TEXT NOT NULL,
  stage TEXT NOT NULL,
  parent_id TEXT NOT NULL DEFAULT '',
  epic_id TEXT NOT NULL DEFAULT '',
  ctx TEXT NOT NULL CHECK (json_valid(ctx)),
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);

-- Hand-over/outbox messages, saved in the same transaction as the workflow
-- transition that produced them.
CREATE TABLE workflow_messages (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  ticket_id INTEGER NOT NULL REFERENCES tickets (id) ON DELETE CASCADE,
  kind TEXT NOT NULL,
  body TEXT NOT NULL,
  stage TEXT NOT NULL,
  event TEXT NOT NULL,
  created_at INTEGER NOT NULL
);
CREATE INDEX workflow_messages_ticket ON workflow_messages (ticket_id, id);

-- A workflow change's response includes the chart's effects; a repeated
-- request id has to answer with the same effects without applying the event
-- again.
ALTER TABLE machine_writes ADD COLUMN effects TEXT NOT NULL DEFAULT '';

-- +goose Down
DROP INDEX workflow_messages_ticket;
DROP TABLE workflow_messages;
DROP TABLE workflows;
ALTER TABLE machine_writes DROP COLUMN effects;

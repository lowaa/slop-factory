-- +goose Up

-- Slop-bot's durable workflow journal: each pending ChangeWorkflow request
-- (with the request id that lets ticketing replay its stored effects), and
-- the workflow messages it has already delivered. Ticketing's workflow row
-- is the source of truth for stage, workers and approved commits; this table
-- only records what slop-bot still owes after a crash.
CREATE TABLE workflow_journal (
  request_id TEXT PRIMARY KEY CHECK (request_id <> ''),
  ticket_id TEXT NOT NULL CHECK (ticket_id <> ''),
  principal TEXT NOT NULL,
  change TEXT NOT NULL,
  state TEXT NOT NULL CHECK (state IN ('pending', 'effects', 'waiting')),
  effects TEXT NOT NULL DEFAULT '[]',
  applied INTEGER NOT NULL DEFAULT 0 CHECK (applied >= 0),
  wait_reason TEXT NOT NULL DEFAULT '',
  meta TEXT NOT NULL DEFAULT '{}',
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE INDEX workflow_journal_ticket ON workflow_journal (ticket_id);

CREATE TABLE workflow_deliveries (
  ticket_id TEXT NOT NULL CHECK (ticket_id <> ''),
  message_id INTEGER NOT NULL CHECK (message_id > 0),
  delivered_at INTEGER NOT NULL,
  PRIMARY KEY (ticket_id, message_id)
);

-- +goose Down

DROP TABLE workflow_deliveries;
DROP TABLE workflow_journal;

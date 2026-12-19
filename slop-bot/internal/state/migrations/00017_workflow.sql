-- +goose Up
CREATE TABLE workflow_tickets (
  ticket_id TEXT PRIMARY KEY,
  kind TEXT NOT NULL,
  role TEXT NOT NULL,
  stage TEXT NOT NULL,
  epic_id TEXT NOT NULL DEFAULT '',
  parent TEXT NOT NULL DEFAULT '',
  pr TEXT NOT NULL DEFAULT '',
  dev_agent TEXT NOT NULL DEFAULT '',
  review_agent TEXT NOT NULL DEFAULT '',
  resume_agent TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);

CREATE INDEX workflow_tickets_epic ON workflow_tickets (epic_id) WHERE epic_id <> '';

-- +goose Down
DROP TABLE workflow_tickets;

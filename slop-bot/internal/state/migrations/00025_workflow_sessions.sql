-- +goose Up
CREATE TABLE workflow_sessions (
  agent_id TEXT PRIMARY KEY,
  ticket_id TEXT NOT NULL,
  role TEXT NOT NULL,
  created_at INTEGER NOT NULL
);

CREATE INDEX workflow_sessions_ticket ON workflow_sessions (ticket_id, created_at);

-- Backfill what the workflow row still knows about existing sessions.
INSERT OR IGNORE INTO workflow_sessions (agent_id, ticket_id, role, created_at)
SELECT dev_agent, ticket_id, 'dev', updated_at FROM workflow_tickets WHERE dev_agent <> '';
INSERT OR IGNORE INTO workflow_sessions (agent_id, ticket_id, role, created_at)
SELECT review_agent, ticket_id, 'review', updated_at FROM workflow_tickets WHERE review_agent <> '';
INSERT OR IGNORE INTO workflow_sessions (agent_id, ticket_id, role, created_at)
SELECT a.id, a.ticket_id, 'lead', a.created_at
FROM agents a JOIN workflow_tickets w ON w.ticket_id = a.ticket_id
WHERE w.kind = 'epic';

-- +goose Down
DROP TABLE workflow_sessions;

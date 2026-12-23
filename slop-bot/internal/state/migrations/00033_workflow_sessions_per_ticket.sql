-- +goose Up

-- A lead who also worked a task has a session on both the epic and the
-- task, so workflow_sessions is keyed by ticket as well as agent.
CREATE TABLE workflow_sessions_new (
  agent_id TEXT NOT NULL,
  ticket_id TEXT NOT NULL,
  role TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  PRIMARY KEY (ticket_id, agent_id)
);

INSERT OR IGNORE INTO workflow_sessions_new (agent_id, ticket_id, role, created_at)
SELECT agent_id, ticket_id, role, created_at FROM workflow_sessions;

DROP TABLE workflow_sessions;
ALTER TABLE workflow_sessions_new RENAME TO workflow_sessions;
CREATE INDEX workflow_sessions_ticket ON workflow_sessions (ticket_id, created_at);

-- Effects a host has already applied for a workflow row transition, so a
-- retry or a host that takes the claim does not repeat them.
CREATE TABLE workflow_effects_applied (
  ticket_id TEXT NOT NULL CHECK (ticket_id <> ''),
  effect_key TEXT NOT NULL CHECK (effect_key <> ''),
  applied_at INTEGER NOT NULL,
  PRIMARY KEY (ticket_id, effect_key)
);

-- +goose Down

DROP TABLE workflow_effects_applied;
CREATE TABLE workflow_sessions_old (
  agent_id TEXT PRIMARY KEY,
  ticket_id TEXT NOT NULL,
  role TEXT NOT NULL,
  created_at INTEGER NOT NULL
);
INSERT OR IGNORE INTO workflow_sessions_old (agent_id, ticket_id, role, created_at)
SELECT agent_id, ticket_id, role, created_at FROM workflow_sessions;
DROP TABLE workflow_sessions;
ALTER TABLE workflow_sessions_old RENAME TO workflow_sessions;
CREATE INDEX workflow_sessions_ticket ON workflow_sessions (ticket_id, created_at);

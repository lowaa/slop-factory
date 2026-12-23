-- +goose NO TRANSACTION
-- +goose Up

-- Role concurrency keys join the runtime-overridable limits, and the role
-- pools (lead/dev/review) join normal and urgent on agents and the queue.
PRAGMA foreign_keys = OFF;

BEGIN IMMEDIATE;

CREATE TABLE concurrency_overrides_new (
  key TEXT PRIMARY KEY CHECK (key IN (
    'concurrency.max_active',
    'concurrency.urgent.max_active',
    'concurrency.leads.max_active',
    'concurrency.devs.max_active',
    'concurrency.reviewers.max_active',
    'concurrency.max_live'
  )),
  value INTEGER NOT NULL CHECK (value >= 1),
  updated_at INTEGER NOT NULL
);
INSERT INTO concurrency_overrides_new (key, value, updated_at)
SELECT key, value, updated_at FROM concurrency_overrides;
DROP TABLE concurrency_overrides;
ALTER TABLE concurrency_overrides_new RENAME TO concurrency_overrides;

CREATE TABLE queue_new (
  ticket_id TEXT PRIMARY KEY CHECK (ticket_id <> ''),
  pool TEXT NOT NULL CHECK (pool IN ('normal', 'urgent', 'lead', 'dev', 'review')),
  lane INTEGER NOT NULL CHECK (lane IN (0, 1)),
  position INTEGER NOT NULL UNIQUE,
  enqueued_at INTEGER NOT NULL
);
INSERT INTO queue_new (ticket_id, pool, lane, position, enqueued_at)
SELECT ticket_id, pool, lane, position, enqueued_at FROM queue;
DROP TABLE queue;
ALTER TABLE queue_new RENAME TO queue;
CREATE INDEX queue_order ON queue (pool, lane, position);

DROP TRIGGER IF EXISTS agents_end_unparked;
DROP TRIGGER IF EXISTS agent_runs_parked_live_insert;
DROP TRIGGER IF EXISTS agent_runs_parked_live;

CREATE TABLE agents_new (
  id TEXT PRIMARY KEY CHECK (id <> '' AND id <> 'user'),
  ticket_id TEXT NOT NULL CHECK (ticket_id <> ''),
  harness TEXT NOT NULL CHECK (harness <> ''),
  driver TEXT NOT NULL CHECK (driver <> ''),
  model TEXT NOT NULL DEFAULT '',
  effort TEXT NOT NULL DEFAULT '',
  conversation_id TEXT NOT NULL DEFAULT '',
  mode TEXT NOT NULL DEFAULT 'programmatic' CHECK (mode IN ('programmatic', 'attached')),
  lease_holder TEXT NOT NULL DEFAULT '',
  lease_expires_at INTEGER,
  tui_session TEXT NOT NULL DEFAULT '',
  pool TEXT NOT NULL CHECK (pool IN ('normal', 'urgent', 'lead', 'dev', 'review')),
  state TEXT NOT NULL CHECK (state IN (
    'starting', 'refining', 'working', 'idle', 'waiting_user', 'discussion',
    'waiting_merge', 'attached', 'released', 'done', 'stalled', 'exited', 'crashed'
  )),
  state_since INTEGER NOT NULL,
  progress_note TEXT NOT NULL DEFAULT '',
  token_hash TEXT NOT NULL UNIQUE CHECK (length(token_hash) = 64 AND token_hash NOT GLOB '*[^0-9a-f]*'),
  created_at INTEGER NOT NULL,
  ended_at INTEGER,
  given_up INTEGER NOT NULL DEFAULT 0 CHECK (given_up IN (0, 1)),
  conversation_dir TEXT NOT NULL DEFAULT '',
  moved_to TEXT NOT NULL DEFAULT '',
  move_model TEXT NOT NULL DEFAULT '',
  move_effort TEXT NOT NULL DEFAULT '',
  move_turning INTEGER NOT NULL DEFAULT 0 CHECK (move_turning IN (0, 1)),
  handover_from TEXT NOT NULL DEFAULT '',
  discussing INTEGER NOT NULL DEFAULT 0,
  CHECK (
    (mode = 'attached' AND lease_holder <> '' AND lease_expires_at IS NOT NULL)
    OR (mode = 'programmatic' AND lease_holder = '' AND lease_expires_at IS NULL)
  ),
  CHECK ((ended_at IS NOT NULL) = (state IN ('released', 'done'))),
  CHECK (given_up = 0 OR state = 'released')
);

INSERT INTO agents_new (
  id, ticket_id, harness, driver, model, effort, conversation_id, mode, lease_holder, lease_expires_at,
  tui_session, pool, state, state_since, progress_note, token_hash, created_at, ended_at, given_up,
  conversation_dir, moved_to, move_model, move_effort, move_turning, handover_from, discussing
)
SELECT
  id, ticket_id, harness, driver, model, effort, conversation_id, mode, lease_holder, lease_expires_at,
  tui_session, pool, state, state_since, progress_note, token_hash, created_at, ended_at, given_up,
  conversation_dir, moved_to, move_model, move_effort, move_turning, handover_from, discussing
FROM agents;

DROP TABLE agents;
ALTER TABLE agents_new RENAME TO agents;

CREATE UNIQUE INDEX agents_live_ticket ON agents (ticket_id) WHERE ended_at IS NULL;
CREATE INDEX agents_ended_at ON agents (ended_at) WHERE ended_at IS NOT NULL;
CREATE INDEX agents_ticket ON agents (ticket_id, created_at);

-- +goose StatementBegin
CREATE TRIGGER agent_runs_parked_live BEFORE UPDATE OF parked_at, agent_id ON agent_runs
WHEN NEW.parked_at IS NOT NULL AND (SELECT ended_at FROM agents WHERE id = NEW.agent_id) IS NOT NULL
BEGIN
  SELECT RAISE(ABORT, 'agent_runs: an ended agent can''t be parked');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER agent_runs_parked_live_insert BEFORE INSERT ON agent_runs
WHEN NEW.parked_at IS NOT NULL AND (SELECT ended_at FROM agents WHERE id = NEW.agent_id) IS NOT NULL
BEGIN
  SELECT RAISE(ABORT, 'agent_runs: an ended agent can''t be parked');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER agents_end_unparked BEFORE UPDATE OF ended_at ON agents
WHEN NEW.ended_at IS NOT NULL AND (SELECT parked_at FROM agent_runs WHERE agent_id = NEW.id) IS NOT NULL
BEGIN
  SELECT RAISE(ABORT, 'agents: a parked agent can''t end');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER retired_agents_insert BEFORE INSERT ON agents
WHEN NEW.ticket_id IN retired_tickets
BEGIN
    SELECT RAISE(ABORT, 'owner expired');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER retired_queue_insert BEFORE INSERT ON queue
WHEN NEW.ticket_id IN retired_tickets
BEGIN
    SELECT RAISE(ABORT, 'owner expired');
END;
-- +goose StatementEnd

CREATE TEMP TABLE migration_fk_check (violations INTEGER NOT NULL CHECK (violations = 0));
INSERT INTO migration_fk_check SELECT count(*) FROM pragma_foreign_key_check;
DROP TABLE migration_fk_check;

COMMIT;

PRAGMA foreign_keys = ON;

-- +goose Down

PRAGMA foreign_keys = OFF;

BEGIN IMMEDIATE;

CREATE TABLE concurrency_overrides_old (
  key TEXT PRIMARY KEY CHECK (key IN ('concurrency.max_active', 'concurrency.urgent.max_active', 'concurrency.max_live')),
  value INTEGER NOT NULL CHECK (value >= 1),
  updated_at INTEGER NOT NULL
);
INSERT INTO concurrency_overrides_old (key, value, updated_at)
SELECT key, value, updated_at FROM concurrency_overrides
WHERE key IN ('concurrency.max_active', 'concurrency.urgent.max_active', 'concurrency.max_live');
DROP TABLE concurrency_overrides;
ALTER TABLE concurrency_overrides_old RENAME TO concurrency_overrides;

CREATE TABLE queue_old (
  ticket_id TEXT PRIMARY KEY CHECK (ticket_id <> ''),
  pool TEXT NOT NULL CHECK (pool IN ('normal', 'urgent')),
  lane INTEGER NOT NULL CHECK (lane IN (0, 1)),
  position INTEGER NOT NULL UNIQUE,
  enqueued_at INTEGER NOT NULL
);
INSERT INTO queue_old (ticket_id, pool, lane, position, enqueued_at)
SELECT ticket_id, pool, lane, position, enqueued_at FROM queue
WHERE pool IN ('normal', 'urgent');
DROP TABLE queue;
ALTER TABLE queue_old RENAME TO queue;
CREATE INDEX queue_order ON queue (pool, lane, position);

DROP TRIGGER agents_end_unparked;
DROP TRIGGER agent_runs_parked_live_insert;
DROP TRIGGER agent_runs_parked_live;

CREATE TABLE agents_old (
  id TEXT PRIMARY KEY CHECK (id <> '' AND id <> 'user'),
  ticket_id TEXT NOT NULL CHECK (ticket_id <> ''),
  harness TEXT NOT NULL CHECK (harness <> ''),
  driver TEXT NOT NULL CHECK (driver <> ''),
  model TEXT NOT NULL DEFAULT '',
  effort TEXT NOT NULL DEFAULT '',
  conversation_id TEXT NOT NULL DEFAULT '',
  mode TEXT NOT NULL DEFAULT 'programmatic' CHECK (mode IN ('programmatic', 'attached')),
  lease_holder TEXT NOT NULL DEFAULT '',
  lease_expires_at INTEGER,
  tui_session TEXT NOT NULL DEFAULT '',
  pool TEXT NOT NULL CHECK (pool IN ('normal', 'urgent')),
  state TEXT NOT NULL CHECK (state IN (
    'starting', 'refining', 'working', 'idle', 'waiting_user', 'discussion',
    'waiting_merge', 'attached', 'released', 'done', 'stalled', 'exited', 'crashed'
  )),
  state_since INTEGER NOT NULL,
  progress_note TEXT NOT NULL DEFAULT '',
  token_hash TEXT NOT NULL UNIQUE CHECK (length(token_hash) = 64 AND token_hash NOT GLOB '*[^0-9a-f]*'),
  created_at INTEGER NOT NULL,
  ended_at INTEGER,
  given_up INTEGER NOT NULL DEFAULT 0 CHECK (given_up IN (0, 1)),
  conversation_dir TEXT NOT NULL DEFAULT '',
  moved_to TEXT NOT NULL DEFAULT '',
  move_model TEXT NOT NULL DEFAULT '',
  move_effort TEXT NOT NULL DEFAULT '',
  move_turning INTEGER NOT NULL DEFAULT 0 CHECK (move_turning IN (0, 1)),
  handover_from TEXT NOT NULL DEFAULT '',
  discussing INTEGER NOT NULL DEFAULT 0,
  CHECK (
    (mode = 'attached' AND lease_holder <> '' AND lease_expires_at IS NOT NULL)
    OR (mode = 'programmatic' AND lease_holder = '' AND lease_expires_at IS NULL)
  ),
  CHECK ((ended_at IS NOT NULL) = (state IN ('released', 'done'))),
  CHECK (given_up = 0 OR state = 'released')
);
INSERT INTO agents_old (
  id, ticket_id, harness, driver, model, effort, conversation_id, mode, lease_holder, lease_expires_at,
  tui_session, pool, state, state_since, progress_note, token_hash, created_at, ended_at, given_up,
  conversation_dir, moved_to, move_model, move_effort, move_turning, handover_from, discussing
)
SELECT
  id, ticket_id, harness, driver, model, effort, conversation_id, mode, lease_holder, lease_expires_at,
  tui_session, CASE WHEN pool IN ('normal', 'urgent') THEN pool ELSE 'normal' END,
  state, state_since, progress_note, token_hash, created_at, ended_at, given_up, conversation_dir,
  moved_to, move_model, move_effort, move_turning, handover_from, discussing
FROM agents;
DROP TABLE agents;
ALTER TABLE agents_old RENAME TO agents;
CREATE UNIQUE INDEX agents_live_ticket ON agents (ticket_id) WHERE ended_at IS NULL;
CREATE INDEX agents_ended_at ON agents (ended_at) WHERE ended_at IS NOT NULL;
CREATE INDEX agents_ticket ON agents (ticket_id, created_at);

-- +goose StatementBegin
CREATE TRIGGER agent_runs_parked_live BEFORE UPDATE OF parked_at, agent_id ON agent_runs
WHEN NEW.parked_at IS NOT NULL AND (SELECT ended_at FROM agents WHERE id = NEW.agent_id) IS NOT NULL
BEGIN
  SELECT RAISE(ABORT, 'agent_runs: an ended agent can''t be parked');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER agent_runs_parked_live_insert BEFORE INSERT ON agent_runs
WHEN NEW.parked_at IS NOT NULL AND (SELECT ended_at FROM agents WHERE id = NEW.agent_id) IS NOT NULL
BEGIN
  SELECT RAISE(ABORT, 'agent_runs: an ended agent can''t be parked');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER agents_end_unparked BEFORE UPDATE OF ended_at ON agents
WHEN NEW.ended_at IS NOT NULL AND (SELECT parked_at FROM agent_runs WHERE agent_id = NEW.id) IS NOT NULL
BEGIN
  SELECT RAISE(ABORT, 'agents: a parked agent can''t end');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER retired_agents_insert BEFORE INSERT ON agents
WHEN NEW.ticket_id IN retired_tickets
BEGIN
    SELECT RAISE(ABORT, 'owner expired');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER retired_queue_insert BEFORE INSERT ON queue
WHEN NEW.ticket_id IN retired_tickets
BEGIN
    SELECT RAISE(ABORT, 'owner expired');
END;
-- +goose StatementEnd

COMMIT;

PRAGMA foreign_keys = ON;

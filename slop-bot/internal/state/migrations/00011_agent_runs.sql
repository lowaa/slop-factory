-- +goose NO TRANSACTION
-- +goose Up

-- What the agent's state machine keeps of one run beside its state (its
-- declaration, the slot it carries, whether it is parked, and the counts
-- and flags its rules decide on) moves out of agents into a table of its
-- own, written with each state move. agents had grown a column per such
-- feature.
--
-- SQLite can't drop a column a table CHECK names (parked_at), so agents is
-- rebuilt as 00006 rebuilt it: foreign keys off, outside goose's
-- transaction, so dropping the old table doesn't cascade to its children.
PRAGMA foreign_keys = OFF;

BEGIN IMMEDIATE;

CREATE TABLE agent_runs (
  -- NOT NULL: SQLite lets a non-INTEGER primary key be NULL.
  agent_id TEXT NOT NULL PRIMARY KEY REFERENCES agents (id) ON DELETE CASCADE,
  -- Nudges in a row: the agent stopped without saying why.
  nudges INTEGER NOT NULL DEFAULT 0 CHECK (nudges >= 0),
  -- Resumes after the harness died since the agent last finished a turn.
  recoveries INTEGER NOT NULL DEFAULT 0 CHECK (recoveries >= 0),
  -- Whether the agent was last told its ticket is blocked.
  blocked_told INTEGER NOT NULL DEFAULT 0 CHECK (blocked_told IN (0, 1)),
  -- What the agent declared, for its turn's end or its hand-back.
  declared TEXT NOT NULL DEFAULT '',
  declared_summary TEXT NOT NULL DEFAULT '',
  -- A slot carried from a hand-back into the next turn.
  holds_slot INTEGER NOT NULL DEFAULT 0 CHECK (holds_slot IN (0, 1)),
  -- When the agent was stopped to free a process; NULL while it has one.
  parked_at INTEGER
);

INSERT INTO agent_runs (agent_id, nudges, recoveries, blocked_told, declared, declared_summary, holds_slot, parked_at)
SELECT id, nudge_count, recoveries, blocked_told, declared, declared_summary, holds_slot, parked_at
FROM agents;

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
  CHECK (
    (mode = 'attached' AND lease_holder <> '' AND lease_expires_at IS NOT NULL)
    OR (mode = 'programmatic' AND lease_holder = '' AND lease_expires_at IS NULL)
  ),
  -- An agent has ended exactly when it is in a state that ends it.
  CHECK ((ended_at IS NOT NULL) = (state IN ('released', 'done'))),
  -- Only a release is given up on: a person's takeover isn't.
  CHECK (given_up = 0 OR state = 'released')
);

INSERT INTO agents_new (
  id, ticket_id, harness, driver, model, effort, conversation_id, mode, lease_holder, lease_expires_at,
  tui_session, pool, state, state_since, progress_note, token_hash, created_at, ended_at, given_up,
  conversation_dir
)
SELECT
  id, ticket_id, harness, driver, model, effort, conversation_id, mode, lease_holder, lease_expires_at,
  tui_session, pool, state, state_since, progress_note, token_hash, created_at, ended_at, given_up,
  conversation_dir
FROM agents;

DROP TABLE agents;
ALTER TABLE agents_new RENAME TO agents;

CREATE UNIQUE INDEX agents_live_ticket ON agents (ticket_id) WHERE ended_at IS NULL;
CREATE INDEX agents_ended_at ON agents (ended_at) WHERE ended_at IS NOT NULL;
CREATE INDEX agents_ticket ON agents (ticket_id, created_at);

-- Only a live agent can be parked: the CHECK agents had, which spans the
-- two tables now, so it is kept by triggers on both sides. An ending
-- unparks the agent first (Agents.SetState).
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

-- With foreign keys off, nothing checked the copy kept every reference
-- whole: fail the migration, rather than commit, if it didn't.
CREATE TEMP TABLE migration_fk_check (violations INTEGER NOT NULL CHECK (violations = 0));
INSERT INTO migration_fk_check SELECT count(*) FROM pragma_foreign_key_check;
DROP TABLE migration_fk_check;

COMMIT;

PRAGMA foreign_keys = ON;

-- +goose Down

PRAGMA foreign_keys = OFF;

BEGIN IMMEDIATE;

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
  nudge_count INTEGER NOT NULL DEFAULT 0 CHECK (nudge_count >= 0),
  declared TEXT NOT NULL DEFAULT '',
  declared_summary TEXT NOT NULL DEFAULT '',
  token_hash TEXT NOT NULL UNIQUE CHECK (length(token_hash) = 64 AND token_hash NOT GLOB '*[^0-9a-f]*'),
  created_at INTEGER NOT NULL,
  ended_at INTEGER,
  blocked_told INTEGER NOT NULL DEFAULT 0 CHECK (blocked_told IN (0, 1)),
  recoveries INTEGER NOT NULL DEFAULT 0 CHECK (recoveries >= 0),
  given_up INTEGER NOT NULL DEFAULT 0 CHECK (given_up IN (0, 1)),
  conversation_dir TEXT NOT NULL DEFAULT '',
  parked_at INTEGER,
  holds_slot INTEGER NOT NULL DEFAULT 0 CHECK (holds_slot IN (0, 1)),
  CHECK (
    (mode = 'attached' AND lease_holder <> '' AND lease_expires_at IS NOT NULL)
    OR (mode = 'programmatic' AND lease_holder = '' AND lease_expires_at IS NULL)
  ),
  CHECK ((ended_at IS NOT NULL) = (state IN ('released', 'done'))),
  CHECK (given_up = 0 OR state = 'released'),
  CHECK (parked_at IS NULL OR ended_at IS NULL)
);

INSERT INTO agents_old (
  id, ticket_id, harness, driver, model, effort, conversation_id, mode, lease_holder, lease_expires_at,
  tui_session, pool, state, state_since, progress_note, nudge_count, declared, declared_summary,
  token_hash, created_at, ended_at, blocked_told, recoveries, given_up, conversation_dir, parked_at,
  holds_slot
)
SELECT
  a.id, a.ticket_id, a.harness, a.driver, a.model, a.effort, a.conversation_id, a.mode, a.lease_holder,
  a.lease_expires_at, a.tui_session, a.pool, a.state, a.state_since, a.progress_note,
  coalesce(r.nudges, 0), coalesce(r.declared, ''), coalesce(r.declared_summary, ''),
  a.token_hash, a.created_at, a.ended_at, coalesce(r.blocked_told, 0), coalesce(r.recoveries, 0),
  a.given_up, a.conversation_dir, r.parked_at, coalesce(r.holds_slot, 0)
FROM agents a LEFT JOIN agent_runs r ON r.agent_id = a.id;

DROP TABLE agent_runs;
DROP TABLE agents;
ALTER TABLE agents_old RENAME TO agents;

CREATE UNIQUE INDEX agents_live_ticket ON agents (ticket_id) WHERE ended_at IS NULL;
CREATE INDEX agents_ended_at ON agents (ended_at) WHERE ended_at IS NOT NULL;
CREATE INDEX agents_ticket ON agents (ticket_id, created_at);

COMMIT;

PRAGMA foreign_keys = ON;

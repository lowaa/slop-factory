-- +goose NO TRANSACTION
-- +goose Up

-- SQLite can't add a CHECK to a table that exists, so agents is rebuilt
-- with them: a new table, the rows copied, the old one dropped and the new
-- one renamed into its place. agent_worktrees and agent_state_changes
-- reference agents ON DELETE CASCADE, so foreign keys must be off while
-- the old table is dropped, or the drop would delete every worktree and
-- all history with it. That pragma is a no-op inside a transaction, hence
-- NO TRANSACTION above and the explicit one below. sqlitex runs migrations
-- on its single write connection, so every statement here shares it.
PRAGMA foreign_keys = OFF;

BEGIN IMMEDIATE;

-- An older slop-bot ended agents without unparking them; an ended agent has
-- no process to be parked from.
UPDATE agents SET parked_at = NULL WHERE ended_at IS NOT NULL;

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
  CHECK (
    (mode = 'attached' AND lease_holder <> '' AND lease_expires_at IS NOT NULL)
    OR (mode = 'programmatic' AND lease_holder = '' AND lease_expires_at IS NULL)
  ),
  -- An agent has ended exactly when it is in a state that ends it.
  CHECK ((ended_at IS NOT NULL) = (state IN ('released', 'done'))),
  -- Only a release is given up on: a person's takeover isn't.
  CHECK (given_up = 0 OR state = 'released'),
  -- Only a live agent can be parked.
  CHECK (parked_at IS NULL OR ended_at IS NULL)
);

INSERT INTO agents_new (
  id, ticket_id, harness, driver, model, effort, conversation_id, mode, lease_holder, lease_expires_at,
  tui_session, pool, state, state_since, progress_note, nudge_count, declared, declared_summary,
  token_hash, created_at, ended_at, blocked_told, recoveries, given_up, conversation_dir, parked_at
)
SELECT
  id, ticket_id, harness, driver, model, effort, conversation_id, mode, lease_holder, lease_expires_at,
  tui_session, pool, state, state_since, progress_note, nudge_count, declared, declared_summary,
  token_hash, created_at, ended_at, blocked_told, recoveries, given_up, conversation_dir, parked_at
FROM agents;

DROP TABLE agents;
ALTER TABLE agents_new RENAME TO agents;

CREATE UNIQUE INDEX agents_live_ticket ON agents (ticket_id) WHERE ended_at IS NULL;
CREATE INDEX agents_ended_at ON agents (ended_at) WHERE ended_at IS NOT NULL;
-- Every agent a ticket had, newest last: LatestForTicket and
-- ReleasedForTicket read ended ones, which agents_live_ticket leaves out.
CREATE INDEX agents_ticket ON agents (ticket_id, created_at);

-- With foreign keys off, nothing checked the copy kept every reference
-- whole: fail the migration, rather than commit, if it didn't.
CREATE TEMP TABLE migration_fk_check (violations INTEGER NOT NULL CHECK (violations = 0));
INSERT INTO migration_fk_check SELECT count(*) FROM pragma_foreign_key_check;
DROP TABLE migration_fk_check;

-- Deleting a message looks up the asks it answered (ON DELETE SET NULL),
-- which was a scan of asks for every message pruned.
CREATE INDEX asks_answer ON asks (answer_message_id);

-- The prune of delivered messages; the expression must match its WHERE.
CREATE INDEX messages_done_at ON messages (coalesce(read_at, delivered_at)) WHERE status <> 'queued';

-- The highest event seq pruning has deleted: a follower whose cursor is
-- below it has missed events, and is told so rather than skipping them.
CREATE TABLE events_pruned (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  through_seq INTEGER NOT NULL CHECK (through_seq > 0)
);

COMMIT;

PRAGMA foreign_keys = ON;

-- +goose Down

PRAGMA foreign_keys = OFF;

BEGIN IMMEDIATE;

DROP TABLE events_pruned;
DROP INDEX messages_done_at;
DROP INDEX asks_answer;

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
  CHECK (
    (mode = 'attached' AND lease_holder <> '' AND lease_expires_at IS NOT NULL)
    OR (mode = 'programmatic' AND lease_holder = '' AND lease_expires_at IS NULL)
  )
);
INSERT INTO agents_old SELECT
  id, ticket_id, harness, driver, model, effort, conversation_id, mode, lease_holder, lease_expires_at,
  tui_session, pool, state, state_since, progress_note, nudge_count, declared, declared_summary,
  token_hash, created_at, ended_at, blocked_told, recoveries, given_up, conversation_dir, parked_at
FROM agents;
DROP TABLE agents;
ALTER TABLE agents_old RENAME TO agents;
CREATE UNIQUE INDEX agents_live_ticket ON agents (ticket_id) WHERE ended_at IS NULL;
CREATE INDEX agents_ended_at ON agents (ended_at) WHERE ended_at IS NOT NULL;

COMMIT;

PRAGMA foreign_keys = ON;

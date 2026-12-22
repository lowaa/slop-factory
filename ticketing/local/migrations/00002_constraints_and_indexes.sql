-- +goose NO TRANSACTION
-- +goose Up

-- SQLite can't add a CHECK to a table that exists, so tickets is rebuilt
-- with one: a new table, the rows copied, the old one dropped and the new
-- one renamed into its place. comments, blockers, events and tickets itself
-- reference tickets, so foreign keys must be off while the old table is
-- dropped; that pragma is a no-op inside a transaction, hence NO
-- TRANSACTION above and the explicit one below. sqlitex runs migrations on
-- its single write connection, so every statement here shares it.
PRAGMA foreign_keys = OFF;

BEGIN IMMEDIATE;

CREATE TABLE tickets_new (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  title TEXT NOT NULL CHECK (title <> ''),
  body TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL CHECK (status IN (
    'preparing', 'discussion', 'open', 'in_progress', 'misconfigured', 'done', 'cancelled')),
  assignee TEXT NOT NULL DEFAULT '',
  harness TEXT NOT NULL DEFAULT '',
  model TEXT NOT NULL DEFAULT '',
  effort TEXT NOT NULL DEFAULT '',
  auto_merge INTEGER NOT NULL DEFAULT 0 CHECK (auto_merge IN (0, 1)),
  urgent INTEGER NOT NULL DEFAULT 0 CHECK (urgent IN (0, 1)),
  urgent_reason TEXT NOT NULL DEFAULT '',
  created_by_agent TEXT,
  parent_id INTEGER REFERENCES tickets (id),
  -- A JSON array of repo names, the primary first: a row whose repos don't
  -- decode would fail every read of it.
  repos TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(repos) AND json_type(repos) = 'array'),
  -- Unix nanoseconds, from the injected clock.
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  CHECK ((created_by_agent IS NULL) = (parent_id IS NULL))
);

INSERT INTO tickets_new (
  id, title, body, status, assignee, harness, model, effort, auto_merge, urgent, urgent_reason,
  created_by_agent, parent_id, repos, created_at, updated_at
)
SELECT
  id, title, body, status, assignee, harness, model, effort, auto_merge, urgent, urgent_reason,
  created_by_agent, parent_id, repos, created_at, updated_at
FROM tickets;
-- The id sequence carries over, so no id is ever handed out twice: the
-- copy alone would restart it at the highest id left.
DELETE FROM sqlite_sequence WHERE name = 'tickets_new';
INSERT INTO sqlite_sequence (name, seq) SELECT 'tickets_new', seq FROM sqlite_sequence WHERE name = 'tickets';

DROP TABLE tickets;
ALTER TABLE tickets_new RENAME TO tickets;

CREATE INDEX tickets_agent_filed ON tickets (status) WHERE created_by_agent IS NOT NULL;
-- The scheduler's lists: by status, and the user's tickets by status.
CREATE INDEX tickets_status ON tickets (status);
CREATE INDEX tickets_assignee ON tickets (assignee, status);

-- With foreign keys off, nothing checked the copy kept every reference
-- whole: fail the migration, rather than commit, if it didn't.
CREATE TEMP TABLE migration_fk_check (violations INTEGER NOT NULL CHECK (violations = 0));
INSERT INTO migration_fk_check SELECT count(*) FROM pragma_foreign_key_check;
DROP TABLE migration_fk_check;

-- The feed's prune, by age.
CREATE INDEX events_at ON events (at);

COMMIT;

PRAGMA foreign_keys = ON;

-- +goose Down

PRAGMA foreign_keys = OFF;

BEGIN IMMEDIATE;

DROP INDEX events_at;

CREATE TABLE tickets_old (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  title TEXT NOT NULL CHECK (title <> ''),
  body TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL CHECK (status IN (
    'preparing', 'discussion', 'open', 'in_progress', 'misconfigured', 'done', 'cancelled')),
  assignee TEXT NOT NULL DEFAULT '',
  harness TEXT NOT NULL DEFAULT '',
  model TEXT NOT NULL DEFAULT '',
  effort TEXT NOT NULL DEFAULT '',
  auto_merge INTEGER NOT NULL DEFAULT 0 CHECK (auto_merge IN (0, 1)),
  urgent INTEGER NOT NULL DEFAULT 0 CHECK (urgent IN (0, 1)),
  urgent_reason TEXT NOT NULL DEFAULT '',
  created_by_agent TEXT,
  parent_id INTEGER REFERENCES tickets (id),
  repos TEXT NOT NULL DEFAULT '[]',
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  CHECK ((created_by_agent IS NULL) = (parent_id IS NULL))
);
INSERT INTO tickets_old SELECT
  id, title, body, status, assignee, harness, model, effort, auto_merge, urgent, urgent_reason,
  created_by_agent, parent_id, repos, created_at, updated_at
FROM tickets;
DELETE FROM sqlite_sequence WHERE name = 'tickets_old';
INSERT INTO sqlite_sequence (name, seq) SELECT 'tickets_old', seq FROM sqlite_sequence WHERE name = 'tickets';
DROP TABLE tickets;
ALTER TABLE tickets_old RENAME TO tickets;
CREATE INDEX tickets_agent_filed ON tickets (status) WHERE created_by_agent IS NOT NULL;

COMMIT;

PRAGMA foreign_keys = ON;

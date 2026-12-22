-- +goose Up

-- The claiming machine's name, for people to read (Ticket.ClaimedHost).
ALTER TABLE tickets ADD COLUMN claimed_host TEXT NOT NULL DEFAULT '';

-- What follows is for the store of a server that several machines reach
-- (slop-tickets); on one machine's own it stays empty. It is kept here, not
-- in a file of its own, so that one file is all there is to back up or move.

-- A credential speaks for one user from one machine. Only its hash is kept.
-- A revoked one stays, to say it existed.
CREATE TABLE machine_tokens (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  hash TEXT NOT NULL UNIQUE,
  user_id TEXT NOT NULL CHECK (user_id <> ''),
  machine TEXT NOT NULL CHECK (machine <> ''),
  name TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  revoked_at INTEGER
);
CREATE INDEX machine_tokens_live ON machine_tokens (machine) WHERE revoked_at IS NULL;

-- The last event each machine has handled: pruning keeps all after it.
CREATE TABLE machine_cursors (
  machine TEXT PRIMARY KEY,
  seq INTEGER NOT NULL
) WITHOUT ROWID;

-- The writes machines have made, by the request id each gave, so one sent
-- again is answered and not repeated.
CREATE TABLE machine_writes (
  machine TEXT NOT NULL,
  request_id TEXT NOT NULL,
  digest TEXT NOT NULL,
  ticket_id INTEGER NOT NULL REFERENCES tickets (id),
  comment_id INTEGER REFERENCES comments (id),
  changed INTEGER NOT NULL DEFAULT 0 CHECK (changed IN (0, 1)),
  at INTEGER NOT NULL,
  PRIMARY KEY (machine, request_id)
) WITHOUT ROWID;
CREATE INDEX machine_writes_at ON machine_writes (at);

-- Names this feed, in the cursors machines are given. A restored backup gets
-- another: its seqs are handed out again for different events, so a cursor
-- from before the restore must not be taken for one of its own.
CREATE TABLE feed_identity (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  epoch TEXT NOT NULL
);
INSERT INTO feed_identity (id, epoch) VALUES (1, lower(hex(randomblob(8))));

-- +goose Down
DROP TABLE feed_identity;
DROP TABLE machine_writes;
DROP TABLE machine_cursors;
DROP TABLE machine_tokens;
ALTER TABLE tickets DROP COLUMN claimed_host;

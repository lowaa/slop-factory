-- +goose Up
-- Keep the numeric primary keys private when this store is a remote
-- system's projection. Its public names must survive a restart.
CREATE TABLE remote_tickets (
  ticket_id INTEGER PRIMARY KEY REFERENCES tickets(id),
  external_id TEXT NOT NULL UNIQUE,
  source TEXT NOT NULL,
  remote_key TEXT NOT NULL UNIQUE
);

CREATE TABLE remote_sources (
  name TEXT PRIMARY KEY,
  source TEXT NOT NULL UNIQUE,
  account TEXT NOT NULL,
  since_seconds INTEGER NOT NULL DEFAULT 0
);

-- GitHub posts every comment as the same login. Preserve the principal
-- that actually authored a comment through this installation.
CREATE TABLE remote_comments (
  ticket_id INTEGER NOT NULL REFERENCES tickets(id),
  remote_key TEXT NOT NULL,
  author_agent TEXT,
  author_ticket INTEGER REFERENCES tickets(id),
  PRIMARY KEY (ticket_id, remote_key)
) WITHOUT ROWID;

-- +goose Down
DROP TABLE remote_comments;
DROP TABLE remote_sources;
DROP TABLE remote_tickets;

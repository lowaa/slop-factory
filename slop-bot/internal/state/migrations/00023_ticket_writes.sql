-- +goose Up
-- A write to a remote ticketing system whose answer hasn't come. Made again
-- under the same id, it is done once.
CREATE TABLE ticket_writes (
    fingerprint TEXT PRIMARY KEY NOT NULL,
    request_id TEXT NOT NULL,
    at INTEGER NOT NULL
);

-- Whether the agent waits to hear how its ticket's discussion was resolved,
-- which the user may do from another host.
ALTER TABLE agents ADD COLUMN discussing INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE agents DROP COLUMN discussing;
DROP TABLE ticket_writes;

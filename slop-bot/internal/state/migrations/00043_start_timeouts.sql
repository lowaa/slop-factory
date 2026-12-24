-- +goose Up

-- The starts of a ticket's agent on this host that ran out of time, in a
-- row: a start that only timed out is tried again after a wait, and the
-- ticket parked as misconfigured once its tries run out. ticket_version is
-- the ticket's version at the last timeout: a ticket the user has changed
-- since (requeued it, say) starts counting again.
CREATE TABLE start_timeouts (
  ticket_id TEXT PRIMARY KEY CHECK (ticket_id <> ''),
  tries INTEGER NOT NULL CHECK (tries > 0),
  retry_at INTEGER NOT NULL,
  ticket_version TEXT NOT NULL
);

-- +goose Down

DROP TABLE start_timeouts;

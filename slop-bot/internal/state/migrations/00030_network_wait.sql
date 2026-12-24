-- +goose Up

-- An outage an agent is waiting out survives a restart: since when its
-- harness hasn't reached its API, how many turns failed for it, and, for an
-- idle agent waiting to try its turn again, when that is due.
ALTER TABLE agent_runs ADD COLUMN network_since INTEGER;
ALTER TABLE agent_runs ADD COLUMN network_tries INTEGER NOT NULL DEFAULT 0 CHECK (network_tries >= 0);
ALTER TABLE agent_runs ADD COLUMN network_retry_at INTEGER;

-- +goose Down

ALTER TABLE agent_runs DROP COLUMN network_retry_at;
ALTER TABLE agent_runs DROP COLUMN network_tries;
ALTER TABLE agent_runs DROP COLUMN network_since;

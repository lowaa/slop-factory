-- +goose Up

-- A plan wait survives a restart alongside the idle state. Its deadline
-- follows the harness's live windows, including any reported since.
ALTER TABLE agent_runs ADD COLUMN limit_wait INTEGER NOT NULL DEFAULT 0 CHECK (limit_wait IN (0, 1));

-- +goose Down

ALTER TABLE agent_runs DROP COLUMN limit_wait;

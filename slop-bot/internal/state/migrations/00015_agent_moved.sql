-- +goose Up

-- The harness a move took the agent's ticket to, set on the agent as the
-- move stops it: the next agent for the ticket starts with a handover from
-- it, and the ticket, in progress or not, wants that agent. '' for an
-- agent that wasn't moved.
ALTER TABLE agents ADD COLUMN moved_to TEXT NOT NULL DEFAULT '';

-- Compare the user's exact request with the ticket on restart, including
-- a model-only move. An adopted turn still needs its commit notice.
ALTER TABLE agents ADD COLUMN move_model TEXT NOT NULL DEFAULT '';
ALTER TABLE agents ADD COLUMN move_effort TEXT NOT NULL DEFAULT '';
ALTER TABLE agents ADD COLUMN move_turning INTEGER NOT NULL DEFAULT 0 CHECK (move_turning IN (0, 1));

-- Until kick-off succeeds a failed start must leave the handover for retry.
ALTER TABLE agents ADD COLUMN handover_from TEXT NOT NULL DEFAULT '';

-- +goose Down

ALTER TABLE agents DROP COLUMN handover_from;
ALTER TABLE agents DROP COLUMN move_turning;
ALTER TABLE agents DROP COLUMN move_effort;
ALTER TABLE agents DROP COLUMN move_model;

ALTER TABLE agents DROP COLUMN moved_to;

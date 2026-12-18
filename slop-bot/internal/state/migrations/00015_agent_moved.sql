-- +goose Up

-- The harness a move took the agent's ticket to, set on the agent as the
-- move stops it: the next agent for the ticket starts with a handover from
-- it, and the ticket, in progress or not, wants that agent. '' for an
-- agent that wasn't moved.
ALTER TABLE agents ADD COLUMN moved_to TEXT NOT NULL DEFAULT '';

-- +goose Down

ALTER TABLE agents DROP COLUMN moved_to;

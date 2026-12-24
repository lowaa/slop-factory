-- +goose Up
-- Whether a system notice is about the ticket and follows it when the
-- agent's role is handed to a successor. Notices about the agent (its
-- nudges and its own turn or stall notices) stay with the agent that ended.
ALTER TABLE messages ADD COLUMN follows_ticket INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE messages DROP COLUMN follows_ticket;

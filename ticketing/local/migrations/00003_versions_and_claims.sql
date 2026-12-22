-- +goose Up

-- version counts the writes that changed a ticket's own fields (Update,
-- Assign), the Ticket.Version a conditional edit names. Every ticket there
-- is starts at 1, as a new one does.
ALTER TABLE tickets ADD COLUMN version INTEGER NOT NULL DEFAULT 1;

-- The machine whose slop-bot works the ticket (Claim); blank when none.
ALTER TABLE tickets ADD COLUMN claimed_by TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE tickets DROP COLUMN claimed_by;
ALTER TABLE tickets DROP COLUMN version;

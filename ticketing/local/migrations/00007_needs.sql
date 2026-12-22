-- +goose Up

-- The labels a machine must provide to claim the ticket (Ticket.Needs), a
-- JSON array like repos. A ticket already there needs nothing.
ALTER TABLE tickets ADD COLUMN needs TEXT NOT NULL DEFAULT '[]'
  CHECK (json_valid(needs) AND json_type(needs) = 'array');

-- +goose Down
ALTER TABLE tickets DROP COLUMN needs;

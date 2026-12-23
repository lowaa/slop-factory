-- +goose Up

-- The user's "not now" to an agent-filed ticket (Ticket.PutOff), and why.
ALTER TABLE tickets ADD COLUMN put_off INTEGER NOT NULL DEFAULT 0 CHECK (put_off IN (0, 1));
ALTER TABLE tickets ADD COLUMN put_off_reason TEXT NOT NULL DEFAULT ''
  CHECK (put_off = 1 OR put_off_reason = '');

-- +goose Down
ALTER TABLE tickets DROP COLUMN put_off_reason;
ALTER TABLE tickets DROP COLUMN put_off;

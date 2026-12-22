-- +goose Up

-- A background ticket runs only on spare capacity (Ticket.Background), and
-- is never also urgent.
ALTER TABLE tickets ADD COLUMN background INTEGER NOT NULL DEFAULT 0
  CHECK (background IN (0, 1) AND NOT (background = 1 AND urgent = 1));

-- +goose Down
ALTER TABLE tickets DROP COLUMN background;

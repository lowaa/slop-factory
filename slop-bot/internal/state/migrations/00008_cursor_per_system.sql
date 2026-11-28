-- +goose Up

-- The ticket feed's cursor is keyed by the ticketing system it came from
-- (backends.Backend.CursorKey: the system, and a remote one's server and
-- tenant), so a config that switches systems never resumes one feed from
-- another's cursor. Local mode, the only system there was, kept its cursor
-- under 'tickets'; moved, it resumes where it was.
UPDATE cursors SET system = 'local' WHERE system = 'tickets';

-- +goose Down
UPDATE cursors SET system = 'tickets' WHERE system = 'local';

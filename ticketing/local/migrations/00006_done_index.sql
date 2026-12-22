-- +goose Up
-- The dashboard's recent completions, newest first: without it each refresh
-- reads every finished ticket there is.
CREATE INDEX tickets_done ON tickets (updated_at DESC) WHERE status = 'done';

-- +goose Down
DROP INDEX tickets_done;

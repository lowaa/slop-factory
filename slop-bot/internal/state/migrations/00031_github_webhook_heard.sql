-- +goose Up
-- How each watched repo's webhook has done, in milliseconds; 0 is never: when
-- its last delivery came, and when a poll last found what none had announced.
ALTER TABLE github_watches ADD COLUMN delivered_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE github_watches ADD COLUMN missed_at INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE github_watches DROP COLUMN missed_at;
ALTER TABLE github_watches DROP COLUMN delivered_at;

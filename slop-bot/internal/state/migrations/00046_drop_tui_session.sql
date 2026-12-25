-- +goose Up
-- Nothing ever set it: a TUI driver derives its tmux session's name from the
-- agent's id.
ALTER TABLE agents DROP COLUMN tui_session;

-- +goose Down
ALTER TABLE agents ADD COLUMN tui_session TEXT NOT NULL DEFAULT '';

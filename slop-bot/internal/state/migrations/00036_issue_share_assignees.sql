-- +goose Up
-- The other people the issue was last seen assigned to on GitHub, sorted
-- and comma-separated, so the user is told of each once: they may want to
-- unassign the ticket here.
ALTER TABLE issue_shares ADD COLUMN told_assignees TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE issue_shares DROP COLUMN told_assignees;

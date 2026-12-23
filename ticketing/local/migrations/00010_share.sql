-- +goose Up

-- The public issue the ticket is shared as (Ticket.Share); blank when it
-- isn't. The issue is 0 while the link is only reserved.
ALTER TABLE tickets ADD COLUMN share_project TEXT NOT NULL DEFAULT '';
ALTER TABLE tickets ADD COLUMN share_issue INTEGER NOT NULL DEFAULT 0 CHECK (share_issue >= 0);
ALTER TABLE tickets ADD COLUMN share_machine TEXT NOT NULL DEFAULT '';
CREATE UNIQUE INDEX tickets_share ON tickets (share_project, share_issue) WHERE share_issue > 0;

-- +goose Down
DROP INDEX tickets_share;
ALTER TABLE tickets DROP COLUMN share_machine;
ALTER TABLE tickets DROP COLUMN share_issue;
ALTER TABLE tickets DROP COLUMN share_project;

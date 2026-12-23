-- +goose Up
-- A user's image on a ticket goes when the ticket does. '' is an input tied
-- to none, as all were before.
ALTER TABLE attachments ADD COLUMN ticket TEXT NOT NULL DEFAULT '';
CREATE INDEX attachments_ticket ON attachments (ticket) WHERE ticket <> '';
-- +goose StatementBegin
CREATE TRIGGER reject_retired_ticket_attachment BEFORE INSERT ON attachments
WHEN NEW.ticket IN retired_tickets
BEGIN
    SELECT RAISE(ABORT, 'ticket expired');
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER reject_retired_ticket_attachment;
DROP INDEX attachments_ticket;
ALTER TABLE attachments DROP COLUMN ticket;

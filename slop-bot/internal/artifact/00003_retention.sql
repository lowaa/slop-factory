-- +goose Up
CREATE TABLE retired_tickets (id TEXT PRIMARY KEY);
-- +goose StatementBegin
CREATE TRIGGER reject_retired_ticket BEFORE INSERT ON revisions
WHEN NEW.ticket IN retired_tickets
BEGIN
    SELECT RAISE(ABORT, 'ticket expired');
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER reject_retired_ticket;
DROP TABLE retired_tickets;

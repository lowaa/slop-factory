-- +goose Up
-- Delayed callbacks (including forge lookups) and commands that passed
-- validation before a purge cannot restore links to a deleted owner.
CREATE TABLE retired_tickets (id TEXT PRIMARY KEY);
CREATE TABLE retired_agents (id TEXT PRIMARY KEY);
CREATE TABLE retired_files (id TEXT PRIMARY KEY);
CREATE TABLE retired_requests (id TEXT PRIMARY KEY);

-- +goose StatementBegin
CREATE TRIGGER retired_agents_insert BEFORE INSERT ON agents
WHEN NEW.ticket_id IN retired_tickets
BEGIN
    SELECT RAISE(ABORT, 'owner expired');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER retired_queue_insert BEFORE INSERT ON queue
WHEN NEW.ticket_id IN retired_tickets
BEGIN
    SELECT RAISE(ABORT, 'owner expired');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER retired_reviews_insert BEFORE INSERT ON reviews
WHEN NEW.ticket_id IN retired_tickets
BEGIN
    SELECT RAISE(ABORT, 'owner expired');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER retired_merge_grants_insert BEFORE INSERT ON merge_grants
WHEN NEW.ticket_id IN retired_tickets
BEGIN
    SELECT RAISE(ABORT, 'owner expired');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER retired_decision_receipts_insert BEFORE INSERT ON decision_receipts
WHEN NEW.ticket_id IN retired_tickets OR NEW.agent_id IN retired_agents
BEGIN
    SELECT RAISE(ABORT, 'owner expired');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER retired_events_insert BEFORE INSERT ON events
WHEN NEW.ticket_id IN retired_tickets OR NEW.agent_id IN retired_agents
BEGIN
    SELECT RAISE(ABORT, 'owner expired');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER retired_transcripts_insert BEFORE INSERT ON transcripts
WHEN NEW.ticket_id IN retired_tickets OR NEW.agent_id IN retired_agents
BEGIN
    SELECT RAISE(ABORT, 'owner expired');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER retired_messages_insert BEFORE INSERT ON messages
WHEN NEW.recipient IN retired_agents OR NEW.sender IN retired_agents
     OR EXISTS (SELECT 1 FROM json_each(NEW.files,'$.refs') f
                WHERE json_extract(f.value,'$.revision_id') IN retired_files)
BEGIN
    SELECT RAISE(ABORT, 'owner expired');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER retired_debt_insert BEFORE INSERT ON debt
WHEN NEW.recorded_by IN retired_tickets OR NEW.paydown_ticket IN retired_tickets OR NEW.closed_by_ticket IN retired_tickets
BEGIN
    SELECT RAISE(ABORT, 'owner expired');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER retired_debt_update BEFORE UPDATE ON debt
WHEN NEW.recorded_by IN retired_tickets OR NEW.paydown_ticket IN retired_tickets OR NEW.closed_by_ticket IN retired_tickets
BEGIN
    SELECT RAISE(ABORT, 'owner expired');
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER retired_agents_insert;
DROP TRIGGER retired_queue_insert;
DROP TRIGGER retired_reviews_insert;
DROP TRIGGER retired_merge_grants_insert;
DROP TRIGGER retired_decision_receipts_insert;
DROP TRIGGER retired_events_insert;
DROP TRIGGER retired_transcripts_insert;
DROP TRIGGER retired_messages_insert;
DROP TRIGGER retired_debt_insert;
DROP TRIGGER retired_debt_update;
DROP TABLE retired_tickets;
DROP TABLE retired_agents;
DROP TABLE retired_files;
DROP TABLE retired_requests;

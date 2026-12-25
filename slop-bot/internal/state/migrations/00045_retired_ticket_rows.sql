-- +goose Up

-- The tables made since 00022 whose rows a purge deletes with their ticket:
-- a late write can't bring those back either. issue_shares has none: the
-- sharing pass still updates a purged ticket's row until it has closed off
-- the issue.

-- +goose StatementBegin
CREATE TRIGGER retired_dropped_reviews_insert BEFORE INSERT ON dropped_reviews
WHEN NEW.ticket_id IN retired_tickets
BEGIN
    SELECT RAISE(ABORT, 'owner expired');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER retired_review_bases_insert BEFORE INSERT ON review_bases
WHEN NEW.ticket_id IN retired_tickets OR NEW.agent_id IN retired_agents
BEGIN
    SELECT RAISE(ABORT, 'owner expired');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER retired_start_timeouts_insert BEFORE INSERT ON start_timeouts
WHEN NEW.ticket_id IN retired_tickets
BEGIN
    SELECT RAISE(ABORT, 'owner expired');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER retired_ticket_branch_names_insert BEFORE INSERT ON ticket_branch_names
WHEN NEW.ticket_id IN retired_tickets
BEGIN
    SELECT RAISE(ABORT, 'owner expired');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER retired_ticket_branches_insert BEFORE INSERT ON ticket_branches
WHEN NEW.ticket_id IN retired_tickets
BEGIN
    SELECT RAISE(ABORT, 'owner expired');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER retired_workflow_journal_insert BEFORE INSERT ON workflow_journal
WHEN NEW.ticket_id IN retired_tickets
BEGIN
    SELECT RAISE(ABORT, 'owner expired');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER retired_workflow_sessions_insert BEFORE INSERT ON workflow_sessions
WHEN NEW.ticket_id IN retired_tickets OR NEW.agent_id IN retired_agents
BEGIN
    SELECT RAISE(ABORT, 'owner expired');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER retired_workflow_tickets_insert BEFORE INSERT ON workflow_tickets
WHEN NEW.ticket_id IN retired_tickets
BEGIN
    SELECT RAISE(ABORT, 'owner expired');
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER retired_dropped_reviews_insert;
DROP TRIGGER retired_review_bases_insert;
DROP TRIGGER retired_start_timeouts_insert;
DROP TRIGGER retired_ticket_branch_names_insert;
DROP TRIGGER retired_ticket_branches_insert;
DROP TRIGGER retired_workflow_journal_insert;
DROP TRIGGER retired_workflow_sessions_insert;
DROP TRIGGER retired_workflow_tickets_insert;

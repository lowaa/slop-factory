-- +goose Up
-- A retry after expiry must not recreate a conversation. Keep only the
-- opaque key, without the settings, fingerprint or conversation ID.
CREATE TABLE retired_creations (request_id TEXT PRIMARY KEY);
CREATE TABLE retired_files (id TEXT PRIMARY KEY);
CREATE TABLE retired_tickets (id TEXT PRIMARY KEY);

-- +goose StatementBegin
CREATE TRIGGER reject_retired_ticket BEFORE INSERT ON conversations
WHEN NEW.scope='ticket' AND NEW.target IN retired_tickets
BEGIN
    SELECT RAISE(ABORT, 'ticket expired');
END;
-- +goose StatementEnd

-- A caller may have resolved the input just before the purge took the writer.
-- +goose StatementBegin
CREATE TRIGGER reject_retired_file BEFORE INSERT ON messages
WHEN EXISTS (SELECT 1 FROM json_each(NEW.artifacts) f
             WHERE json_extract(f.value,'$.revision_id') IN retired_files)
BEGIN
    SELECT RAISE(ABORT, 'attachment expired');
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER reject_retired_file;
DROP TRIGGER reject_retired_ticket;
DROP TABLE retired_tickets;
DROP TABLE retired_files;
DROP TABLE retired_creations;

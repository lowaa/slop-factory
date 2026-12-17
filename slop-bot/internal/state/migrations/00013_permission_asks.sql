-- +goose Up

-- A permission ask is a harness asking, mid-turn, whether one tool call may
-- run: the request (its harness id, the tool and its whole input, where it
-- runs, why), as JSON. NULL for a question. A plain answer never closes
-- one: only an allow or a deny of that request does, or the request
-- closing without one, which closed_note then says.
ALTER TABLE asks ADD COLUMN permission TEXT CHECK (permission IS NULL OR (json_valid(permission) AND json_type(permission) = 'object'));
ALTER TABLE asks ADD COLUMN closed_note TEXT NOT NULL DEFAULT '';
CREATE INDEX asks_open_permissions ON asks (message_id) WHERE closed_at IS NULL AND permission IS NOT NULL;

-- +goose Down

DROP INDEX asks_open_permissions;
ALTER TABLE asks DROP COLUMN closed_note;
ALTER TABLE asks DROP COLUMN permission;

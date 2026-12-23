-- +goose Up

-- What the host holding a ticket's claim has already delivered and carried
-- out lives with the workflow row so moving a ticket to another host does not
-- repeat old hand-overs or effects.
ALTER TABLE workflows ADD COLUMN delivered_message_id INTEGER NOT NULL DEFAULT 0 CHECK (delivered_message_id >= 0);
ALTER TABLE workflows ADD COLUMN applied_effects TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(applied_effects));

-- +goose Down

ALTER TABLE workflows DROP COLUMN applied_effects;
ALTER TABLE workflows DROP COLUMN delivered_message_id;

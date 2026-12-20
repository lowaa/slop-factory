-- +goose Up
-- Keep accepted references even when a queue is cancelled. Only files
-- actually passed to the driver are context on a later turn.
CREATE TABLE file_sends (
    message_id INTEGER PRIMARY KEY REFERENCES messages(id) ON DELETE CASCADE
);
CREATE VIEW file_references AS
    SELECT m.conversation_id, m.id AS message_id,
           json_extract(f.value, '$.revision_id') AS revision_id, f.key AS position,
           coalesce(json_extract(f.value, '$.ticket'), '') AS ticket,
           json_extract(f.value, '$.delivery') AS delivery
    FROM messages m, json_each(m.artifacts) f;

-- +goose Down
DROP VIEW file_references;
DROP TABLE file_sends;

-- +goose Up
ALTER TABLE messages ADD COLUMN files TEXT CHECK (files IS NULL OR json_valid(files));

CREATE VIEW file_references AS
    SELECT m.id AS message_id, m.recipient AS agent_id, r.agent_id AS original_agent,
           json_extract(m.files, '$.ticket') AS ticket_id,
           json_extract(f.value, '$.revision_id') AS revision_id, f.key AS position,
           coalesce(json_extract(f.value, '$.ticket'), '') AS ticket,
           json_extract(f.value, '$.delivery') AS delivery
    FROM messages m LEFT JOIN message_receipts r ON r.message_id=m.id,
         json_each(m.files, '$.refs') f;

-- +goose Down
DROP VIEW file_references;
ALTER TABLE messages DROP COLUMN files;

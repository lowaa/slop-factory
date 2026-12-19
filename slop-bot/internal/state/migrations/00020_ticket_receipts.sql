-- +goose Up
CREATE TABLE ticket_receipts (
    request_id TEXT PRIMARY KEY NOT NULL,
    fingerprint BLOB NOT NULL,
    result TEXT NOT NULL DEFAULT ''
);

-- +goose Down
DROP TABLE ticket_receipts;

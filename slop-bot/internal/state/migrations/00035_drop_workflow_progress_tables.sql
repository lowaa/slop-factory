-- +goose Up

-- Delivered messages and applied effects now live on the ticketing workflow
-- row, so a host that takes over a moved ticket sees them too.
DROP TABLE IF EXISTS workflow_deliveries;
DROP TABLE IF EXISTS workflow_effects_applied;

-- +goose Down

CREATE TABLE workflow_deliveries (
    ticket_id TEXT NOT NULL,
    message_id INTEGER NOT NULL,
    delivered_at INTEGER NOT NULL,
    PRIMARY KEY (ticket_id, message_id)
);

CREATE TABLE workflow_effects_applied (
    ticket_id TEXT NOT NULL,
    effect_key TEXT NOT NULL,
    applied_at INTEGER NOT NULL,
    PRIMARY KEY (ticket_id, effect_key)
);

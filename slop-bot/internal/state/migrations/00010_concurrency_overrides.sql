-- +goose Up

-- The runtime overrides of the config file's concurrency limits (`slop-bot
-- concurrency set`), which outlive a restart. A key is the file's own. The
-- rule across keys (max_live covers every slot) depends on the file's
-- values too, so it is checked in the write's transaction, not here.
CREATE TABLE concurrency_overrides (
  key TEXT PRIMARY KEY CHECK (key IN ('concurrency.max_active', 'concurrency.urgent.max_active', 'concurrency.max_live')),
  value INTEGER NOT NULL CHECK (value >= 1),
  updated_at INTEGER NOT NULL
);

-- +goose Down

DROP TABLE concurrency_overrides;

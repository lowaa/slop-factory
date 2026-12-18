-- +goose Up

-- The tech-debt log: debt agents (or the user) noticed and didn't fix, for
-- audits to read and pay down. recorded_by is the ticket whose agent
-- recorded it, '' for the user. paydown_ticket is the ticket filed to pay
-- it down while that ticket is live: done closes the item, cancelled
-- clears the link. Kept for good: it is the audits' history.
CREATE TABLE debt (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  repo TEXT NOT NULL CHECK (repo <> ''),
  path TEXT NOT NULL DEFAULT '',
  line INTEGER NOT NULL DEFAULT 0 CHECK (line >= 0 AND (line = 0 OR path <> '')),
  kind TEXT NOT NULL DEFAULT '',
  body TEXT NOT NULL CHECK (body <> ''),
  recorded_by TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  paydown_ticket TEXT NOT NULL DEFAULT '',
  closed_at INTEGER,
  close_reason TEXT NOT NULL DEFAULT '',
  closed_by_ticket TEXT NOT NULL DEFAULT '',
  -- A closed item has its reason, and is no longer waiting on a paydown.
  CHECK ((closed_at IS NULL AND close_reason = '' AND closed_by_ticket = '')
    OR (closed_at IS NOT NULL AND close_reason <> '' AND paydown_ticket = ''))
);
CREATE INDEX debt_open_place ON debt (repo, path) WHERE closed_at IS NULL;
CREATE INDEX debt_paydown ON debt (paydown_ticket) WHERE paydown_ticket <> '';

-- +goose Down

DROP INDEX debt_paydown;
DROP INDEX debt_open_place;
DROP TABLE debt;

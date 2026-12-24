-- +goose Up
-- Failed checks already notified, so repeated webhook and poll deliveries
-- for one run do not notify again. Keyed by run id when the forge gives
-- one: a re-run failing again on the same commit is a new run and notifies
-- again; with no run id the key falls back to the check name.
CREATE TABLE check_notices (
  review_url TEXT NOT NULL,
  head TEXT NOT NULL CHECK (head <> ''),
  check_name TEXT NOT NULL CHECK (check_name <> ''),
  run_id TEXT NOT NULL DEFAULT '',
  notified_at INTEGER NOT NULL,
  PRIMARY KEY (review_url, head, check_name, run_id)
);

-- +goose Down
DROP TABLE check_notices;

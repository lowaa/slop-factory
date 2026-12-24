-- +goose Up
-- Failed required checks already notified, so repeated webhook and poll
-- deliveries for one PR, commit and check do not notify again.
CREATE TABLE check_notices (
  review_url TEXT NOT NULL,
  head TEXT NOT NULL CHECK (head <> ''),
  check_name TEXT NOT NULL CHECK (check_name <> ''),
  notified_at INTEGER NOT NULL,
  PRIMARY KEY (review_url, head, check_name)
);

-- +goose Down
DROP TABLE check_notices;

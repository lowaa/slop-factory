-- +goose Up

-- Whether a review was linked on evidence that this store's ticket made it
-- (package reviews): every review linked before is unproven, until checked.
ALTER TABLE reviews ADD COLUMN verified INTEGER NOT NULL DEFAULT 0 CHECK (verified IN (0, 1));

-- Links the upgrade's check found weren't the ticket's, kept so the user can
-- see what was dropped (slop-bot branches).
CREATE TABLE dropped_reviews (
  ticket_id TEXT NOT NULL CHECK (ticket_id <> ''),
  repo TEXT NOT NULL CHECK (repo <> ''),
  url TEXT NOT NULL,
  number INTEGER NOT NULL,
  branch TEXT NOT NULL,
  why TEXT NOT NULL CHECK (why <> ''),
  dropped_at INTEGER NOT NULL,
  PRIMARY KEY (ticket_id, repo, url)
);

-- +goose Down
DROP TABLE dropped_reviews;
ALTER TABLE reviews DROP COLUMN verified;

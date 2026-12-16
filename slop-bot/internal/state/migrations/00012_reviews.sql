-- +goose Up

-- Each ticket's review (pull request, merge request) per repo, as slop-bot
-- last found it on the repo's forge. It is the ticket's, not an agent's, so
-- it outlives the agent that opened it, and is kept with the ticket's
-- history after it ends.
CREATE TABLE reviews (
  ticket_id TEXT NOT NULL CHECK (ticket_id <> ''),
  repo TEXT NOT NULL CHECK (repo <> ''),
  url TEXT NOT NULL CHECK (url <> ''),
  number INTEGER NOT NULL CHECK (number > 0),
  state TEXT NOT NULL CHECK (state IN ('open', 'merged', 'closed')),
  branch TEXT NOT NULL,
  checked_at INTEGER NOT NULL,
  PRIMARY KEY (ticket_id, repo)
);

-- +goose Down

DROP TABLE reviews;

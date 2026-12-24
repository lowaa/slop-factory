-- +goose Up

-- review_bases is the PR head map a reviewer agent was given when it started,
-- so its approval names the commits it actually read.
CREATE TABLE review_bases (
  ticket_id TEXT NOT NULL,
  agent_id TEXT NOT NULL,
  heads TEXT NOT NULL,
  PRIMARY KEY (ticket_id, agent_id)
);

-- +goose Down

DROP TABLE review_bases;

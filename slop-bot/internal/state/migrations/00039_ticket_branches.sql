-- +goose Up

-- The branches each ticket has really been on, in each repo: cut for it, or
-- a worktree of its seen on them. What a ticket's branches are is read here,
-- not guessed from a name another slop-bot's ticket of the same number can
-- share. how is how it was learnt: 'cut', 'worktree', or 'upgrade' for what
-- the worktrees this host knew of were on when it moved to store ids.
CREATE TABLE ticket_branches (
  ticket_id TEXT NOT NULL CHECK (ticket_id <> ''),
  repo TEXT NOT NULL CHECK (repo <> ''),
  branch TEXT NOT NULL CHECK (branch <> ''),
  how TEXT NOT NULL CHECK (how IN ('cut', 'worktree', 'upgrade')),
  PRIMARY KEY (ticket_id, repo, branch)
);

-- The store id a ticket's new branches are named with, once chosen: its
-- store's (slop-bot/<store>/t<ticket>/...), or '' for the names from before
-- store ids (slop-bot/t<ticket>/...), which a ticket this host had already
-- worked keeps, and so does one whose ticket server is too old to have an id.
CREATE TABLE ticket_branch_names (
  ticket_id TEXT PRIMARY KEY CHECK (ticket_id <> ''),
  store_id TEXT NOT NULL,
  upgraded INTEGER NOT NULL DEFAULT 0 CHECK (upgraded IN (0, 1))
);

INSERT OR IGNORE INTO ticket_branches (ticket_id, repo, branch, how)
SELECT a.ticket_id, w.repo, w.branch, 'upgrade'
FROM agent_worktrees w JOIN agents a ON a.id = w.agent_id
WHERE w.branch <> '';

INSERT OR IGNORE INTO ticket_branch_names (ticket_id, store_id, upgraded)
SELECT ticket_id, '', 1 FROM agents
UNION
SELECT ticket_id, '', 1 FROM reviews;

-- +goose Down
DROP TABLE ticket_branch_names;
DROP TABLE ticket_branches;

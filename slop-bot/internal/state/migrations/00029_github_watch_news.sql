-- +goose Up
-- When the watch began telling of new issues, pull requests, their events
-- and commits: what happened before is old, though within what is read again.
-- 0 for a watch from before, which starts on its next look.
ALTER TABLE github_watches ADD COLUMN widened INTEGER NOT NULL DEFAULT 0;

-- Each open pull request's head when it was last read, to tell new commits by.
CREATE TABLE github_heads (
    project TEXT NOT NULL REFERENCES github_watches (project) ON DELETE CASCADE,
    number INTEGER NOT NULL,
    sha TEXT NOT NULL,
    PRIMARY KEY (project, number)
);

-- Links slop-bot puts with a message: JSON [{"label", "url"}], or NULL.
ALTER TABLE messages ADD COLUMN links TEXT;

-- +goose Down
ALTER TABLE messages DROP COLUMN links;
DROP TABLE github_heads;
ALTER TABLE github_watches DROP COLUMN widened;

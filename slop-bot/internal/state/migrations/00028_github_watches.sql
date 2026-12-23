-- +goose Up
-- The GitHub repos watched for what other people write there, and how far
-- each has been read.
CREATE TABLE github_watches (
    project TEXT PRIMARY KEY NOT NULL,
    -- The repo's name in the config.
    repo TEXT NOT NULL,
    -- What was written before this is old: from before the watching began, or
    -- told already.
    since INTEGER NOT NULL
);

-- What the user was told of since then, so that it isn't told twice.
CREATE TABLE github_seen (
    project TEXT NOT NULL REFERENCES github_watches (project) ON DELETE CASCADE,
    -- Its kind and GitHub's id: "comment:12".
    item TEXT NOT NULL,
    written_at INTEGER NOT NULL,
    PRIMARY KEY (project, item)
);

-- +goose Down
DROP TABLE github_seen;
DROP TABLE github_watches;

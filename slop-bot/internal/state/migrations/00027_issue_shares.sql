-- +goose Up
-- The tickets this machine keeps a public issue for, and what it last
-- published of each. The link itself is on the ticket; what is here is only
-- the publishing's: the approved text until the issue is made, and what to
-- compare with to see whether anything is to be sent.
CREATE TABLE issue_shares (
    ticket_id TEXT PRIMARY KEY NOT NULL,
    project TEXT NOT NULL,
    -- 0 until the issue is made.
    issue INTEGER NOT NULL DEFAULT 0,
    -- What the issue's body carries to be found by, should GitHub's answer to
    -- making it be lost.
    mark TEXT NOT NULL DEFAULT '',
    -- 1 once making the issue has been tried.
    tried INTEGER NOT NULL DEFAULT 0,
    title TEXT NOT NULL,
    body TEXT NOT NULL DEFAULT '',
    issue_state TEXT NOT NULL DEFAULT '',
    comment_id INTEGER NOT NULL DEFAULT 0,
    note TEXT NOT NULL DEFAULT '',
    -- A later title that wasn't published, as it says something private.
    withheld TEXT NOT NULL DEFAULT '',
    -- Why the last try failed; blank when it didn't.
    problem TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL
);

-- +goose Down
DROP TABLE issue_shares;

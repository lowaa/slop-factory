-- +goose Up

-- A new declaration gets new ids, even for the same URL. A poll still in
-- flight for the old declaration must not consume the new one.
CREATE TABLE review_watches (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    agent_id TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    url TEXT NOT NULL CHECK (url <> ''),
    UNIQUE (agent_id, url)
);

-- Before watches were recorded, the cache is the only structured link
-- to the reviews an agent was waiting on.
INSERT OR IGNORE INTO review_watches (agent_id, url)
SELECT a.id, r.url FROM agents a JOIN reviews r ON r.ticket_id = a.ticket_id
WHERE a.state = 'waiting_merge' AND (r.state = 'open' OR r.checked_at >= a.state_since);

-- +goose Down

DROP TABLE review_watches;

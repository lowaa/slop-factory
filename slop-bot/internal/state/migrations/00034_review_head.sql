-- +goose Up

-- Head is the commit the forge's review is at (the last commit on the
-- branch, or merged); approval in the workflow chart names the commits a
-- person saw, so slop-bot needs it.
ALTER TABLE reviews ADD COLUMN head TEXT NOT NULL DEFAULT '';

-- +goose Down

ALTER TABLE reviews DROP COLUMN head;

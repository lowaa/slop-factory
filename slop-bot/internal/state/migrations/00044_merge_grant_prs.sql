-- +goose Up

-- The pull requests a go-ahead was given for: the ticket's verified review
-- links when the user gave it, as a JSON list of URLs. The merge guard lets
-- an agent merge only those, so a go-ahead lapses when the link changes.
-- NULL is a go-ahead given before this column: it covers any of the
-- ticket's verified links.
ALTER TABLE merge_grants ADD COLUMN prs TEXT;

-- +goose Down
ALTER TABLE merge_grants DROP COLUMN prs;

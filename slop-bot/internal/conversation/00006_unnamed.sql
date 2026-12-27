-- +goose Up
-- Whether the title only stands in for a name that nobody has thought of yet.
-- The title can't tell: a user may choose the same words.
ALTER TABLE conversations ADD COLUMN unnamed INTEGER NOT NULL DEFAULT 0;
-- What the Voice page called a new chat until now, with the time it was made.
UPDATE conversations SET unnamed=1
    WHERE scope='global' AND title GLOB 'Voice chat, *[0-9]:[0-9][0-9]*';

-- +goose Down
ALTER TABLE conversations DROP COLUMN unnamed;

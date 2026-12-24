-- +goose Up

-- The store's id (ident.StoreID), made once here and never changed: what
-- slop-bot names a ticket's branches with, so two stores' ticket 3 don't
-- share them. 's' and ten random hex digits: never 't' first, nothing of the
-- user or the machine in it.
CREATE TABLE store (
  singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
  store_id TEXT NOT NULL CHECK (store_id GLOB 's[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]')
);
INSERT INTO store (singleton, store_id) VALUES (1, 's' || lower(hex(randomblob(5))));

-- +goose Down
DROP TABLE store;

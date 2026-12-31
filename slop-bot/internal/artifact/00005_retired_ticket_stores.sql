-- +goose Up

-- Two ticket stores both have a ticket 3, so a retired ticket is one of a
-- store: retired, it mustn't refuse the rows of another store's ticket with
-- its number. The triggers and queries that ask read a view of the ones of
-- the store in use, which each start of the daemon names
-- (state.UseTicketStore). Those from before this have no store until the
-- first start that can say (''), and apply until then.
CREATE TABLE retired_store_tickets (
    store TEXT NOT NULL,
    id TEXT NOT NULL,
    PRIMARY KEY (store, id)
);
INSERT INTO retired_store_tickets (store, id) SELECT '', id FROM retired_tickets;
DROP TABLE retired_tickets;

CREATE TABLE ticket_store (
    singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
    store TEXT NOT NULL
);
INSERT INTO ticket_store (singleton, store) VALUES (1, '');

CREATE VIEW retired_tickets AS
SELECT id FROM retired_store_tickets WHERE store = (SELECT store FROM ticket_store);

-- +goose Down
DROP VIEW retired_tickets;
CREATE TABLE retired_tickets (id TEXT PRIMARY KEY);
INSERT INTO retired_tickets (id) SELECT DISTINCT id FROM retired_store_tickets;
DROP TABLE retired_store_tickets;
DROP TABLE ticket_store;

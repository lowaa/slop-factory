-- +goose Up

-- Whether an agent handed back from an attach still holds its slot into its
-- first turn. It was kept only in memory; it is written with the state, in
-- the same row and transaction as each move (Transition.HoldsSlot), so a
-- restart can't find a state and a slot that disagree.
ALTER TABLE agents ADD COLUMN holds_slot INTEGER NOT NULL DEFAULT 0 CHECK (holds_slot IN (0, 1));

-- +goose Down

ALTER TABLE agents DROP COLUMN holds_slot;

-- +goose Up
-- Each request's routing: the directory it was made from, the pin that chose its account and why, and the account it
-- resolved to. A request stored before this migration reads '' in each.
ALTER TABLE requests ADD COLUMN directory TEXT NOT NULL DEFAULT '';
ALTER TABLE requests ADD COLUMN pinned_by TEXT NOT NULL DEFAULT '';
ALTER TABLE requests ADD COLUMN resolved_account TEXT NOT NULL DEFAULT '';
ALTER TABLE requests ADD COLUMN reason TEXT NOT NULL DEFAULT '';

-- Spend by seat reads through this index.
CREATE INDEX requests_seat_started_at ON requests (seat, started_at);

-- Each seat's key as a fingerprint, with the unix second it was read at. The ledger never holds a key.
CREATE TABLE seat_keys (
    seat TEXT PRIMARY KEY,
    fingerprint TEXT NOT NULL,
    read_at INTEGER NOT NULL
);

-- +goose Down
DROP TABLE seat_keys;
DROP INDEX requests_seat_started_at;
ALTER TABLE requests DROP COLUMN reason;
ALTER TABLE requests DROP COLUMN resolved_account;
ALTER TABLE requests DROP COLUMN pinned_by;
ALTER TABLE requests DROP COLUMN directory;

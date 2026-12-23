-- +goose Up
-- Latest completed pinned check. A failed check can have no quota headers.
CREATE TABLE account_pings (
    account TEXT PRIMARY KEY,
    request_id INTEGER NOT NULL REFERENCES requests(id),
    checked_at INTEGER NOT NULL,
    access_status TEXT NOT NULL CHECK (access_status IN ('active','expired','rejected','unknown'))
);

-- +goose Down
DROP TABLE account_pings;

-- +goose Up
-- Each entry holds the event and its complete resulting snapshot. Only new
-- identities are projected here, not identities carried over from older heads.
CREATE TABLE fleet_capacity_entries (
    slot TEXT NOT NULL CHECK (slot <> ''),
    revision INTEGER NOT NULL CHECK (revision > 0),
    entry_id TEXT NOT NULL UNIQUE CHECK (entry_id <> ''),
    ruling_id TEXT UNIQUE CHECK (ruling_id <> ''),
    intent_id TEXT UNIQUE CHECK (intent_id <> ''),
    intent_ruling TEXT UNIQUE,
    receipt_id TEXT UNIQUE CHECK (receipt_id <> ''),
    receipt_for TEXT UNIQUE,
    due_usec INTEGER,
    entry_blob BLOB NOT NULL CHECK (length(entry_blob) > 0),
    PRIMARY KEY (slot, revision),
    UNIQUE (slot, ruling_id),
    UNIQUE (slot, intent_id),
    CHECK ((intent_id IS NULL) = (intent_ruling IS NULL)),
    CHECK ((receipt_id IS NULL) = (receipt_for IS NULL)),
    CHECK (receipt_for <> intent_id),
    FOREIGN KEY (slot, intent_ruling) REFERENCES fleet_capacity_entries(slot, ruling_id),
    FOREIGN KEY (slot, receipt_for) REFERENCES fleet_capacity_entries(slot, intent_id)
);
CREATE INDEX fleet_capacity_due ON fleet_capacity_entries(due_usec, slot) WHERE due_usec IS NOT NULL;

-- +goose StatementBegin
CREATE TRIGGER fleet_capacity_head BEFORE INSERT ON fleet_capacity_entries
WHEN NEW.revision <> 1 + coalesce((SELECT max(revision) FROM fleet_capacity_entries WHERE slot = NEW.slot), 0)
BEGIN
    SELECT RAISE(ABORT, 'stale fleet capacity head');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER fleet_capacity_no_update BEFORE UPDATE ON fleet_capacity_entries
BEGIN
    SELECT RAISE(ABORT, 'immutable fleet capacity entry');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER fleet_capacity_no_delete BEFORE DELETE ON fleet_capacity_entries
BEGIN
    SELECT RAISE(ABORT, 'immutable fleet capacity entry');
END;
-- +goose StatementEnd

-- A loss can close many attempts, but an attempt is accounted only once.
CREATE TABLE fleet_capacity_accounts (
    attempt_id TEXT NOT NULL PRIMARY KEY,
    request_id TEXT NOT NULL,
    result_id TEXT NOT NULL UNIQUE,
    wake_id TEXT NOT NULL UNIQUE,
    entry_id TEXT NOT NULL REFERENCES fleet_capacity_entries(entry_id),
    FOREIGN KEY (request_id, attempt_id) REFERENCES fleet_records(request_id, record_id),
    FOREIGN KEY (request_id, result_id) REFERENCES fleet_records(request_id, record_id),
    FOREIGN KEY (request_id, wake_id) REFERENCES fleet_records(request_id, record_id)
);
CREATE INDEX fleet_capacity_by_entry ON fleet_capacity_accounts(entry_id);
-- +goose StatementBegin
CREATE TRIGGER fleet_capacity_account_no_update BEFORE UPDATE ON fleet_capacity_accounts
BEGIN
    SELECT RAISE(ABORT, 'immutable fleet capacity account');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER fleet_capacity_account_no_delete BEFORE DELETE ON fleet_capacity_accounts
BEGIN
    SELECT RAISE(ABORT, 'immutable fleet capacity account');
END;
-- +goose StatementEnd

-- +goose Down
DROP TABLE fleet_capacity_accounts;
DROP TABLE fleet_capacity_entries;

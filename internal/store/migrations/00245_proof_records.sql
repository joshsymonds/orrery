-- +goose Up
-- No derivation from current membership or from an old run's item label.
CREATE TABLE proof_pins (
    change_id TEXT PRIMARY KEY NOT NULL REFERENCES epics(id),
    version INTEGER NOT NULL CHECK (version > 0),
    git_object TEXT NOT NULL CHECK (git_object <> ''),
    sha256 TEXT NOT NULL CHECK (sha256 <> ''),
    pin_json BLOB NOT NULL CHECK (length(pin_json) > 0)
) WITHOUT ROWID;

-- One atomic append owns one global snapshot sequence. Compare the last
-- sequence of this Change, not the last activity of unrelated Changes.
CREATE TABLE proof_writes (
    seq INTEGER PRIMARY KEY,
    change_id TEXT NOT NULL REFERENCES epics(id),
    write_id TEXT NOT NULL CHECK (write_id <> ''),
    digest TEXT NOT NULL CHECK (digest <> ''),
    previous INTEGER NOT NULL CHECK (previous >= 0),
    delivery_snapshot TEXT NOT NULL,
    UNIQUE(change_id, write_id),
    UNIQUE(change_id, previous)
);
CREATE INDEX proof_writes_history ON proof_writes(change_id, seq);

CREATE TABLE proof_records (
    id TEXT PRIMARY KEY NOT NULL CHECK (id <> ''),
    write_seq INTEGER NOT NULL REFERENCES proof_writes(seq),
    version INTEGER NOT NULL CHECK (version > 0),
    kind TEXT NOT NULL CHECK (kind <> ''),
    request_id TEXT NOT NULL,
    contract TEXT NOT NULL,
    contract_version INTEGER NOT NULL,
    plan INTEGER NOT NULL,
    requirement TEXT NOT NULL,
    record_pb BLOB NOT NULL CHECK (length(record_pb) > 0)
) WITHOUT ROWID;
CREATE INDEX proof_records_page ON proof_records(write_seq, id);
CREATE INDEX proof_records_claim ON proof_records(contract, contract_version, plan, requirement, write_seq);
CREATE INDEX proof_records_request ON proof_records(request_id, write_seq);

-- Edges have their own record, authority, reason and append time. A new
-- judgment can cite the same source as another without sharing its verdict.
CREATE TABLE proof_links (
    id TEXT PRIMARY KEY NOT NULL REFERENCES proof_records(id),
    from_id TEXT NOT NULL REFERENCES proof_records(id),
    to_id TEXT NOT NULL REFERENCES proof_records(id),
    relation TEXT NOT NULL CHECK (relation <> ''),
    CHECK (from_id <> to_id),
    UNIQUE(from_id, relation, to_id)
) WITHOUT ROWID;
CREATE INDEX proof_links_reverse ON proof_links(to_id, relation, from_id);

-- Reverse index for authorization, including reads via the old run endpoint.
CREATE TABLE proof_outputs (
    observation_id TEXT NOT NULL REFERENCES proof_records(id),
    run TEXT NOT NULL REFERENCES evidence_runs(id),
    kind TEXT NOT NULL CHECK (kind <> ''),
    name TEXT NOT NULL,
    PRIMARY KEY (observation_id, run, kind, name)
) WITHOUT ROWID;
CREATE INDEX proof_outputs_run ON proof_outputs(run, name, kind);

-- Guard INSERT OR REPLACE too: SQLite may omit implicit DELETE triggers.
-- +goose StatementBegin
CREATE TRIGGER proof_pins_insert BEFORE INSERT ON proof_pins
WHEN EXISTS (SELECT 1 FROM proof_pins WHERE change_id = NEW.change_id)
BEGIN SELECT RAISE(ABORT, 'proof pin already exists'); END;
CREATE TRIGGER proof_pins_update BEFORE UPDATE ON proof_pins
BEGIN SELECT RAISE(ABORT, 'immutable proof pin'); END;
CREATE TRIGGER proof_pins_delete BEFORE DELETE ON proof_pins
BEGIN SELECT RAISE(ABORT, 'immutable proof pin'); END;

CREATE TRIGGER proof_writes_insert BEFORE INSERT ON proof_writes
WHEN NEW.previous <> COALESCE((SELECT MAX(seq) FROM proof_writes WHERE change_id = NEW.change_id), 0)
  OR EXISTS (SELECT 1 FROM proof_writes WHERE change_id = NEW.change_id AND write_id = NEW.write_id)
  OR NEW.seq <> COALESCE((SELECT MAX(seq) FROM proof_writes), 0) + 1
BEGIN SELECT RAISE(ABORT, 'stale or duplicate proof write'); END;
CREATE TRIGGER proof_writes_update BEFORE UPDATE ON proof_writes
BEGIN SELECT RAISE(ABORT, 'immutable proof write'); END;
CREATE TRIGGER proof_writes_delete BEFORE DELETE ON proof_writes
BEGIN SELECT RAISE(ABORT, 'immutable proof write'); END;

CREATE TRIGGER proof_records_insert BEFORE INSERT ON proof_records
WHEN EXISTS (SELECT 1 FROM proof_records WHERE id = NEW.id)
BEGIN SELECT RAISE(ABORT, 'proof record already exists'); END;
CREATE TRIGGER proof_records_update BEFORE UPDATE ON proof_records
BEGIN SELECT RAISE(ABORT, 'immutable proof record'); END;
CREATE TRIGGER proof_records_delete BEFORE DELETE ON proof_records
BEGIN SELECT RAISE(ABORT, 'immutable proof record'); END;

CREATE TRIGGER proof_links_insert BEFORE INSERT ON proof_links
WHEN EXISTS (SELECT 1 FROM proof_links WHERE id = NEW.id OR
    (from_id = NEW.from_id AND relation = NEW.relation AND to_id = NEW.to_id))
BEGIN SELECT RAISE(ABORT, 'proof link already exists'); END;
CREATE TRIGGER proof_links_update BEFORE UPDATE ON proof_links
BEGIN SELECT RAISE(ABORT, 'immutable proof link'); END;
CREATE TRIGGER proof_links_delete BEFORE DELETE ON proof_links
BEGIN SELECT RAISE(ABORT, 'immutable proof link'); END;

CREATE TRIGGER proof_outputs_insert BEFORE INSERT ON proof_outputs
WHEN EXISTS (SELECT 1 FROM proof_outputs WHERE observation_id = NEW.observation_id
    AND run = NEW.run AND kind = NEW.kind AND name = NEW.name)
BEGIN SELECT RAISE(ABORT, 'proof output already exists'); END;
CREATE TRIGGER proof_outputs_update BEFORE UPDATE ON proof_outputs
BEGIN SELECT RAISE(ABORT, 'immutable proof output'); END;
CREATE TRIGGER proof_outputs_delete BEFORE DELETE ON proof_outputs
BEGIN SELECT RAISE(ABORT, 'immutable proof output'); END;
-- +goose StatementEnd

-- +goose Down
DROP TABLE proof_outputs;
DROP TABLE proof_links;
DROP TABLE proof_records;
DROP TABLE proof_writes;
DROP TABLE proof_pins;

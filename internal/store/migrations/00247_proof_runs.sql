-- +goose Up
-- One physical attempt per generation. Retire the old reservation in the
-- same transaction that inserts its successor. Cost lives on the observation.
CREATE TABLE proof_runs (
    work_id TEXT NOT NULL CHECK (work_id <> ''),
    generation INTEGER NOT NULL CHECK (typeof(generation) = 'integer' AND generation > 0),
    isolation TEXT NOT NULL CHECK (isolation <> ''),
    reservation TEXT NOT NULL CHECK (reservation <> ''),
    source_id TEXT NOT NULL REFERENCES proof_records(id),
    manifest_id TEXT NOT NULL REFERENCES proof_records(id),
    attempt_id TEXT UNIQUE REFERENCES proof_records(id),
    warden_request TEXT UNIQUE,
    warden_work TEXT,
    warden_attempt TEXT,
    run TEXT UNIQUE REFERENCES evidence_runs(id),
    state TEXT NOT NULL CHECK (state IN ('reserved','running','retired')),
    PRIMARY KEY (work_id, generation)
) WITHOUT ROWID;
CREATE UNIQUE INDEX proof_runs_live ON proof_runs(isolation, reservation) WHERE state <> 'retired';
CREATE UNIQUE INDEX proof_runs_owner ON proof_runs(work_id) WHERE state <> 'retired';

-- +goose StatementBegin
CREATE TRIGGER proof_runs_generation BEFORE INSERT ON proof_runs
WHEN NEW.generation <> COALESCE((SELECT max(generation) FROM proof_runs WHERE work_id = NEW.work_id), 0) + 1
BEGIN
    SELECT RAISE(ABORT, 'invalid proof generation');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER proof_runs_identity BEFORE UPDATE ON proof_runs
WHEN OLD.work_id <> NEW.work_id OR OLD.generation <> NEW.generation
    OR OLD.isolation <> NEW.isolation OR OLD.reservation <> NEW.reservation
    OR OLD.source_id <> NEW.source_id OR OLD.manifest_id <> NEW.manifest_id
    OR (OLD.attempt_id IS NOT NULL AND OLD.attempt_id IS NOT NEW.attempt_id)
    OR OLD.state = 'retired' OR (OLD.state = 'running' AND NEW.state = 'reserved')
BEGIN
    SELECT RAISE(ABORT, 'immutable proof run identity');
END;
-- +goose StatementEnd

CREATE TABLE proof_run_members (
    work_id TEXT NOT NULL,
    generation INTEGER NOT NULL,
    member TEXT NOT NULL CHECK (member <> ''),
    PRIMARY KEY (work_id, generation, member),
    FOREIGN KEY (work_id, generation) REFERENCES proof_runs(work_id, generation)
) WITHOUT ROWID;

CREATE TABLE proof_run_consumers (
    work_id TEXT NOT NULL,
    generation INTEGER NOT NULL,
    member TEXT NOT NULL,
    consumer_key BLOB NOT NULL CHECK (length(consumer_key) > 0),
    request_record TEXT NOT NULL REFERENCES proof_records(id),
    detached INTEGER NOT NULL DEFAULT 0 CHECK (detached IN (0,1)),
    PRIMARY KEY (work_id, generation, member, consumer_key),
    FOREIGN KEY (work_id, generation, member) REFERENCES proof_run_members(work_id, generation, member)
) WITHOUT ROWID;

CREATE TABLE proof_run_events (
    event_id TEXT PRIMARY KEY NOT NULL CHECK (event_id <> ''),
    work_id TEXT NOT NULL,
    generation INTEGER NOT NULL,
    write_seq INTEGER NOT NULL REFERENCES proof_writes(seq),
    FOREIGN KEY (work_id, generation) REFERENCES proof_runs(work_id, generation)
) WITHOUT ROWID;

CREATE TABLE proof_run_results (
    work_id TEXT NOT NULL,
    generation INTEGER NOT NULL,
    member TEXT NOT NULL,
    observation_id TEXT NOT NULL REFERENCES proof_records(id),
    PRIMARY KEY (work_id, generation, member, observation_id),
    FOREIGN KEY (work_id, generation, member) REFERENCES proof_run_members(work_id, generation, member)
) WITHOUT ROWID;

-- +goose Down
DROP TABLE proof_run_results;
DROP TABLE proof_run_events;
DROP TABLE proof_run_consumers;
DROP TABLE proof_run_members;
DROP TABLE proof_runs;

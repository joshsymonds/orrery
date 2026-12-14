-- +goose Up
-- Legacy work has no R1 lease. Store its original requester projection separately.
CREATE TABLE signal_requests (
    request_id TEXT NOT NULL PRIMARY KEY CHECK (request_id <> ''),
    project TEXT NOT NULL CHECK (project <> ''),
    requester TEXT NOT NULL CHECK (requester <> ''),
    workload TEXT NOT NULL CHECK (workload <> ''),
    environment TEXT NOT NULL CHECK (environment <> ''),
    arrived_usec INTEGER NOT NULL,
    request_pb BLOB NOT NULL CHECK (length(request_pb) > 0)
);
CREATE INDEX signal_requester ON signal_requests(project, requester, arrived_usec, request_id);
CREATE INDEX signal_comparable ON signal_requests(project, workload, environment, arrived_usec, request_id);
CREATE TABLE signal_work_keys (
    repository TEXT NOT NULL CHECK (repository <> ''),
    work_kind INTEGER NOT NULL CHECK (work_kind > 0),
    work_id TEXT NOT NULL CHECK (work_id <> ''),
    request_id TEXT NOT NULL REFERENCES signal_requests(request_id),
    PRIMARY KEY (repository, work_kind, work_id)
);
CREATE INDEX signal_keys_by_request ON signal_work_keys(request_id);
CREATE TABLE signal_attempts (
    attempt_id TEXT NOT NULL PRIMARY KEY CHECK (attempt_id <> ''),
    request_id TEXT NOT NULL REFERENCES signal_requests(request_id),
    attempt_no INTEGER NOT NULL CHECK (attempt_no > 0),
    grant_id TEXT CHECK (grant_id <> ''),
    started_usec INTEGER NOT NULL,
    completed_usec INTEGER,
    feedback_pb BLOB CHECK (length(feedback_pb) > 0),
    CHECK ((completed_usec IS NULL) = (feedback_pb IS NULL)),
    UNIQUE (request_id, attempt_no)
);
CREATE INDEX signal_by_grant ON signal_attempts(grant_id, attempt_id);
-- Node samples live in host_health; the index follows that table's retention.
-- Non-node samples have their own protobuf instead, never synthetic health.
CREATE TABLE signal_samples (
    sample_id TEXT NOT NULL PRIMARY KEY CHECK (sample_id <> ''),
    machine_id TEXT NOT NULL CHECK (machine_id <> ''),
    incarnation TEXT NOT NULL CHECK (incarnation <> ''),
    boot_id TEXT,
    source TEXT NOT NULL CHECK (source <> ''),
    observed_usec INTEGER,
    received_usec INTEGER NOT NULL,
    health_id INTEGER UNIQUE REFERENCES host_health(id) ON DELETE CASCADE,
    sample_pb BLOB CHECK (length(sample_pb) > 0),
    CHECK ((health_id IS NULL) <> (sample_pb IS NULL))
);
CREATE INDEX signal_sample_window ON signal_samples(machine_id, incarnation, received_usec, sample_id);
CREATE INDEX signal_sample_boot ON signal_samples(machine_id, incarnation, boot_id, source, observed_usec, sample_id);

-- +goose Down
DROP TABLE signal_samples;
DROP TABLE signal_attempts;
DROP TABLE signal_work_keys;
DROP TABLE signal_requests;

-- +goose Up
-- Immutable FleetRequest and FleetRecord protobufs. Indexed columns are projections,
-- not substitutes for the original pins, timestamps, fences or partial readings.
CREATE TABLE fleet_requests (
    request_id TEXT NOT NULL PRIMARY KEY CHECK (request_id <> ''),
    arrived_usec INTEGER NOT NULL,
    request_pb BLOB NOT NULL CHECK (length(request_pb) > 0)
);
CREATE INDEX fleet_request_age ON fleet_requests(arrived_usec, request_id);

-- One request can bind several identities (e.g. a capture and the runs it proves).
CREATE TABLE fleet_work_pins (
    repository TEXT NOT NULL CHECK (repository <> ''),
    work_kind INTEGER NOT NULL CHECK (work_kind > 0),
    work_id TEXT NOT NULL CHECK (work_id <> ''),
    request_id TEXT NOT NULL REFERENCES fleet_requests(request_id),
    PRIMARY KEY (repository, work_kind, work_id)
);
CREATE INDEX fleet_pins_by_request ON fleet_work_pins(request_id);

-- Sequence is per request. A stale append cannot overwrite a newer owner.
CREATE TABLE fleet_records (
    record_id TEXT NOT NULL PRIMARY KEY CHECK (record_id <> ''),
    request_id TEXT NOT NULL REFERENCES fleet_requests(request_id),
    sequence INTEGER NOT NULL CHECK (sequence > 0),
    body_tag INTEGER NOT NULL CHECK (body_tag > 0),
    supersedes TEXT CHECK (supersedes <> record_id),
    record_pb BLOB NOT NULL CHECK (length(record_pb) > 0),
    UNIQUE (request_id, sequence),
    UNIQUE (request_id, record_id),
    FOREIGN KEY (request_id, supersedes) REFERENCES fleet_records(request_id, record_id)
);
CREATE UNIQUE INDEX fleet_successor ON fleet_records(supersedes) WHERE supersedes IS NOT NULL;

-- +goose Down
DROP TABLE fleet_records;
DROP TABLE fleet_work_pins;
DROP TABLE fleet_requests;

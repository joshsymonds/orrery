-- +goose Up
-- Admission changes compare the fleet head as well as every affected queue
-- revision and R1 head. Unrelated wake arrivals need not invalidate a board.
CREATE TABLE fleet_ruling_head (
    singleton INTEGER NOT NULL PRIMARY KEY CHECK (singleton = 1),
    generation INTEGER NOT NULL CHECK (generation >= 0)
);
INSERT INTO fleet_ruling_head (singleton, generation) VALUES (1, 0);

-- One queue. Only a bound entry can own R1 records. A diagnostic carries
-- redacted work identities and findings, never synthetic pins or an invocation.
CREATE TABLE fleet_queue (
    request_id TEXT NOT NULL PRIMARY KEY CHECK (request_id <> ''),
    bound_id TEXT UNIQUE REFERENCES fleet_requests(request_id),
    diagnostic TEXT,
    arrived_usec INTEGER NOT NULL,
    revision INTEGER NOT NULL CHECK (revision > 0),
    state TEXT NOT NULL CHECK (state <> ''),
    previous_attempt TEXT,
    CHECK ((bound_id IS NOT NULL AND bound_id = request_id AND diagnostic IS NULL)
        OR (bound_id IS NULL AND diagnostic IS NOT NULL AND length(diagnostic) > 0 AND previous_attempt IS NULL)),
    FOREIGN KEY (bound_id, previous_attempt) REFERENCES fleet_records(request_id, record_id)
);
CREATE INDEX fleet_queue_age ON fleet_queue(arrived_usec, request_id);

-- Immutable, redacted snapshot and ordered return. References into R1, not
-- copies of request or record protobufs. A fleet-only batch has no targets.
CREATE TABLE fleet_snapshots (
    snapshot_id TEXT NOT NULL PRIMARY KEY CHECK (snapshot_id <> ''),
    generation INTEGER NOT NULL CHECK (generation >= 0),
    taken_usec INTEGER NOT NULL,
    board TEXT NOT NULL CHECK (length(board) > 0)
);
CREATE TABLE fleet_decisions (
    decision_id TEXT NOT NULL PRIMARY KEY CHECK (decision_id <> ''),
    snapshot_id TEXT NOT NULL UNIQUE REFERENCES fleet_snapshots(snapshot_id),
    decided_usec INTEGER NOT NULL,
    actions TEXT NOT NULL CHECK (length(actions) > 0)
);
CREATE TABLE fleet_decision_targets (
    decision_id TEXT NOT NULL REFERENCES fleet_decisions(decision_id),
    request_id TEXT NOT NULL REFERENCES fleet_queue(request_id),
    revision INTEGER NOT NULL CHECK (revision > 0),
    sequence INTEGER NOT NULL CHECK (sequence >= 0),
    latency_usec INTEGER NOT NULL CHECK (latency_usec >= 0),
    ruling_id TEXT,
    PRIMARY KEY (decision_id, request_id),
    UNIQUE (request_id, revision),
    FOREIGN KEY (request_id, ruling_id) REFERENCES fleet_records(request_id, record_id)
);

-- One immutable reason per event, grouped into incidents at delivery. Due
-- also represents an explicit next look. Ack by ID, never by lane or time.
CREATE TABLE fleet_reasons (
    reason_id TEXT NOT NULL PRIMARY KEY CHECK (reason_id <> ''),
    lane TEXT NOT NULL CHECK (lane IN ('arrival', 'distress')),
    incident_id TEXT NOT NULL CHECK (incident_id <> ''),
    raised_usec INTEGER NOT NULL,
    due_usec INTEGER NOT NULL,
    detail TEXT NOT NULL CHECK (length(detail) > 0),
    acknowledged_by TEXT REFERENCES fleet_decisions(decision_id)
);
CREATE INDEX fleet_due ON fleet_reasons(due_usec, reason_id) WHERE acknowledged_by IS NULL;
CREATE TABLE fleet_warden_holds (
    hold_id TEXT NOT NULL PRIMARY KEY CHECK (hold_id <> ''),
    decision_id TEXT NOT NULL REFERENCES fleet_decisions(decision_id),
    scope TEXT NOT NULL CHECK (length(scope) > 0),
    reason TEXT NOT NULL CHECK (length(reason) > 0),
    look_id TEXT NOT NULL REFERENCES fleet_reasons(reason_id),
    lifted_by TEXT REFERENCES fleet_decisions(decision_id)
);

-- The R1 attempt links grant, lease, holder and incarnation. Watchdog, shed,
-- loss, cancellation and completion contend for the same single claim.
CREATE TABLE fleet_attempt_fences (
    attempt_id TEXT NOT NULL PRIMARY KEY,
    request_id TEXT NOT NULL REFERENCES fleet_queue(bound_id),
    claim_id TEXT NOT NULL UNIQUE CHECK (claim_id <> ''),
    cause TEXT NOT NULL CHECK (cause <> ''),
    claimed_usec INTEGER NOT NULL,
    result_id TEXT UNIQUE,
    reoffered_revision INTEGER CHECK (reoffered_revision IS NULL OR (reoffered_revision > 0 AND result_id IS NOT NULL)),
    FOREIGN KEY (request_id, attempt_id) REFERENCES fleet_records(request_id, record_id),
    FOREIGN KEY (request_id, result_id) REFERENCES fleet_records(request_id, record_id)
);

-- +goose Down
DROP TABLE fleet_attempt_fences;
DROP TABLE fleet_warden_holds;
DROP TABLE fleet_reasons;
DROP TABLE fleet_decision_targets;
DROP TABLE fleet_decisions;
DROP TABLE fleet_snapshots;
DROP TABLE fleet_queue;
DROP TABLE fleet_ruling_head;

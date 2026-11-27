-- +goose Up
-- A judge's undetermined answer is a verdict: verdict may be undetermined, beside holds and fails, so a run whose judge
-- found that the evidence shows neither keeps that answer, with its reasoning in judge_reason, where it kept no verdict
-- before. The count of gatherers that left a brief goes: none decides anything, since a gatherer that leaves a brief on
-- purpose ends it, and one that crashed hands it on. retried is 1 for a run that a retry of its node started, which is
-- judged afresh rather than taking an earlier run's verdict, and 0 otherwise, as every run stored before it reads.
-- evidence_runs is rebuilt with undetermined in its verdict check, without that count and with retried, as 00113 rebuilt
-- it: the old table is renamed out of the way, the table is created under its name, the rows are copied across as they
-- are, and the old table is dropped. No trigger, view or foreign key names evidence_runs, so the rename rewrites nothing.
ALTER TABLE evidence_runs RENAME TO evidence_runs_old;

CREATE TABLE evidence_runs (
    id TEXT PRIMARY KEY,
    epic TEXT NOT NULL,
    item TEXT NOT NULL,
    revision TEXT NOT NULL,
    phase TEXT NOT NULL CHECK (phase IN ('red', 'green')),
    source TEXT NOT NULL CHECK (source IN ('captured', 'supplied')),
    state TEXT NOT NULL CHECK (state IN ('waiting', 'gathering', 'judging', 'ended')),
    spec TEXT NOT NULL,
    grant_id TEXT NOT NULL DEFAULT '',
    holder TEXT NOT NULL DEFAULT '',
    exit INTEGER NOT NULL DEFAULT 0,
    timed_out INTEGER NOT NULL DEFAULT 0,
    not_captured TEXT NOT NULL DEFAULT '',
    log_hash TEXT NOT NULL DEFAULT '',
    log_bytes INTEGER NOT NULL DEFAULT 0,
    judge_step TEXT NOT NULL DEFAULT '',
    judges INTEGER NOT NULL DEFAULT 0,
    verdict TEXT NOT NULL DEFAULT '' CHECK (verdict IN ('', 'holds', 'fails', 'undetermined')),
    judge_reason TEXT NOT NULL DEFAULT '',
    passed INTEGER NOT NULL DEFAULT 0,
    created INTEGER NOT NULL,
    ended INTEGER NOT NULL DEFAULT 0,
    stderr_hash TEXT NOT NULL DEFAULT '',
    stderr_bytes INTEGER NOT NULL DEFAULT 0,
    capture TEXT NOT NULL DEFAULT '',
    gatherer TEXT NOT NULL DEFAULT '',
    retried INTEGER NOT NULL DEFAULT 0 CHECK (retried IN (0, 1))
);

INSERT INTO evidence_runs (
    id, epic, item, revision, phase, source, state, spec, grant_id, holder, exit, timed_out, not_captured, log_hash,
    log_bytes, judge_step, judges, verdict, judge_reason, passed, created, ended, stderr_hash, stderr_bytes, capture,
    gatherer
)
SELECT
    id, epic, item, revision, phase, source, state, spec, grant_id, holder, exit, timed_out, not_captured, log_hash,
    log_bytes, judge_step, judges, verdict, judge_reason, passed, created, ended, stderr_hash, stderr_bytes, capture,
    gatherer
FROM evidence_runs_old;

DROP TABLE evidence_runs_old;

CREATE INDEX evidence_runs_epic_created ON evidence_runs (epic, created);

-- +goose Down
-- evidence_runs is rebuilt as 00113 left it, with no undetermined in its verdict check and with gatherers. A run judged
-- undetermined keeps no verdict, as it did before, and keeps its judge reason, every run counts no gatherers, and
-- retried goes.
ALTER TABLE evidence_runs RENAME TO evidence_runs_old;

CREATE TABLE evidence_runs (
    id TEXT PRIMARY KEY,
    epic TEXT NOT NULL,
    item TEXT NOT NULL,
    revision TEXT NOT NULL,
    phase TEXT NOT NULL CHECK (phase IN ('red', 'green')),
    source TEXT NOT NULL CHECK (source IN ('captured', 'supplied')),
    state TEXT NOT NULL CHECK (state IN ('waiting', 'gathering', 'judging', 'ended')),
    spec TEXT NOT NULL,
    grant_id TEXT NOT NULL DEFAULT '',
    holder TEXT NOT NULL DEFAULT '',
    exit INTEGER NOT NULL DEFAULT 0,
    timed_out INTEGER NOT NULL DEFAULT 0,
    not_captured TEXT NOT NULL DEFAULT '',
    log_hash TEXT NOT NULL DEFAULT '',
    log_bytes INTEGER NOT NULL DEFAULT 0,
    judge_step TEXT NOT NULL DEFAULT '',
    judges INTEGER NOT NULL DEFAULT 0,
    verdict TEXT NOT NULL DEFAULT '' CHECK (verdict IN ('', 'holds', 'fails')),
    judge_reason TEXT NOT NULL DEFAULT '',
    passed INTEGER NOT NULL DEFAULT 0,
    created INTEGER NOT NULL,
    ended INTEGER NOT NULL DEFAULT 0,
    stderr_hash TEXT NOT NULL DEFAULT '',
    stderr_bytes INTEGER NOT NULL DEFAULT 0,
    capture TEXT NOT NULL DEFAULT '',
    gatherer TEXT NOT NULL DEFAULT '',
    gatherers INTEGER NOT NULL DEFAULT 0
);

INSERT INTO evidence_runs (
    id, epic, item, revision, phase, source, state, spec, grant_id, holder, exit, timed_out, not_captured, log_hash,
    log_bytes, judge_step, judges, verdict, judge_reason, passed, created, ended, stderr_hash, stderr_bytes, capture,
    gatherer
)
SELECT
    id, epic, item, revision, phase, source, state, spec, grant_id, holder, exit, timed_out, not_captured, log_hash,
    log_bytes, judge_step, judges, CASE WHEN verdict = 'undetermined' THEN '' ELSE verdict END, judge_reason, passed,
    created, ended, stderr_hash, stderr_bytes, capture, gatherer
FROM evidence_runs_old;

DROP TABLE evidence_runs_old;

CREATE INDEX evidence_runs_epic_created ON evidence_runs (epic, created);

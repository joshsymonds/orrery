-- +goose Up
-- A change of approach on a task that has not started stores its version of source planner. That version starts no try,
-- so ApproachStands does not count it as a change of approach that stands. The source CHECK admits planner beside the
-- sources it had.
--
-- The table is rebuilt, since SQLite cannot change a CHECK constraint. Every stored row keeps its values and its order.
ALTER TABLE epic_task_versions RENAME TO epic_task_versions_before_planner;
CREATE TABLE epic_task_versions (
    epic TEXT NOT NULL,
    task INTEGER NOT NULL,
    version INTEGER NOT NULL,
    source TEXT NOT NULL
        CHECK (source IN ('planner', 'orchestrator', 'grant', 'rescue', 'approach', 'carry', 'send_back')),
    decision TEXT NOT NULL DEFAULT '',
    step TEXT NOT NULL DEFAULT '',
    reason TEXT NOT NULL,
    deliverable TEXT,
    files TEXT,
    test_changes TEXT,
    gate TEXT,
    evidence TEXT,
    state TEXT NOT NULL DEFAULT 'applied' CHECK (state IN ('checking', 'applied', 'refused')),
    red_run TEXT NOT NULL DEFAULT '',
    refusal TEXT NOT NULL DEFAULT '',
    created INTEGER NOT NULL,
    settled INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (epic, task, version)
);
INSERT INTO epic_task_versions (
    epic, task, version, source, decision, step, reason, deliverable, files, test_changes, gate, evidence, state,
    red_run, refusal, created, settled
)
SELECT epic, task, version, source, decision, step, reason, deliverable, files, test_changes, gate, evidence, state,
    red_run, refusal, created, settled
FROM epic_task_versions_before_planner;
DROP TABLE epic_task_versions_before_planner;

-- +goose Down
-- The planner versions the narrower CHECK refuses are removed first, as 00074 removes the send_back rows it refuses. The
-- table is then rebuilt with the CHECK it had.
DELETE FROM epic_task_versions WHERE source = 'planner';

ALTER TABLE epic_task_versions RENAME TO epic_task_versions_planner;
CREATE TABLE epic_task_versions (
    epic TEXT NOT NULL,
    task INTEGER NOT NULL,
    version INTEGER NOT NULL,
    source TEXT NOT NULL
        CHECK (source IN ('orchestrator', 'grant', 'rescue', 'approach', 'carry', 'send_back')),
    decision TEXT NOT NULL DEFAULT '',
    step TEXT NOT NULL DEFAULT '',
    reason TEXT NOT NULL,
    deliverable TEXT,
    files TEXT,
    test_changes TEXT,
    gate TEXT,
    evidence TEXT,
    state TEXT NOT NULL DEFAULT 'applied' CHECK (state IN ('checking', 'applied', 'refused')),
    red_run TEXT NOT NULL DEFAULT '',
    refusal TEXT NOT NULL DEFAULT '',
    created INTEGER NOT NULL,
    settled INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (epic, task, version)
);
INSERT INTO epic_task_versions (
    epic, task, version, source, decision, step, reason, deliverable, files, test_changes, gate, evidence, state,
    red_run, refusal, created, settled
)
SELECT epic, task, version, source, decision, step, reason, deliverable, files, test_changes, gate, evidence, state,
    red_run, refusal, created, settled
FROM epic_task_versions_planner;
DROP TABLE epic_task_versions_planner;

-- +goose Up
-- A node check may belong to a step: each test run an agent gate's return asks for runs as a node check of the gate's
-- step, in the step's workspace on the step's host, and its epic is the step's epic, '' for a step with none. step is the
-- id of that step, and '' for every other check, which runs in its epic's repository on its epic's host.
ALTER TABLE epic_node_checks ADD COLUMN step TEXT NOT NULL DEFAULT '';
CREATE INDEX epic_node_checks_step ON epic_node_checks (step) WHERE step != '';

-- A task review's test runs ran as test runner steps after the review, for its verifiers to read. The review's own step
-- now runs them, as node checks of that step, so the table goes, with the runs it held. Nothing else reads it.
DROP TABLE epic_task_test_runs;

-- +goose Down
-- The table comes back empty, as 00104_task_split_test_runs.sql made it, and the column and its index go.
CREATE TABLE epic_task_test_runs (
    epic TEXT NOT NULL,
    task INTEGER NOT NULL,
    generation INTEGER NOT NULL,
    attempt INTEGER NOT NULL,
    review INTEGER NOT NULL,
    position INTEGER NOT NULL,
    command TEXT NOT NULL,
    revision TEXT NOT NULL,
    step TEXT NOT NULL DEFAULT '',
    output TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (epic, task, generation, attempt, review, position)
);
DROP INDEX epic_node_checks_step;
ALTER TABLE epic_node_checks DROP COLUMN step;

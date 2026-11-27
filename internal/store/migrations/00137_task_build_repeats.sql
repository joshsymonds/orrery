-- +goose Up
-- rebriefs held the first line of each failure an orchestrator's re_brief answered, so a second re_brief on the same
-- first line was refused. A re_brief is now carried out as every other decision is, so the column is renamed decided
-- and emptied. decided holds the key of the last rerun, grant or re_brief orreryd carried out on the task's request: the
-- decision, the spec the implementer runs under once it is applied, the tasks it waits for, the attempt, the commit the
-- implementer's worktree holds and the request it answers. A decision whose key equals it would send the implementer
-- back exactly as before, so it is handed to the planner instead. '' for none.
ALTER TABLE epic_tasks RENAME COLUMN rebriefs TO decided;
UPDATE epic_tasks SET decided = '';

-- silent holds the key of the implementer's last return that gave no verdict: the attempt and spec version it ran
-- under, the step's end, reason and kept return, and the commit its worktree holds. A no verdict whose key differs
-- reruns the implementer; one whose key equals it, with no new commit, spends the attempt. '' for none.
ALTER TABLE epic_tasks ADD COLUMN silent TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE epic_tasks DROP COLUMN silent;
ALTER TABLE epic_tasks RENAME COLUMN decided TO rebriefs;
UPDATE epic_tasks SET rebriefs = '';

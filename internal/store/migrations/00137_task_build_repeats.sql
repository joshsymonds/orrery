-- +goose Up
-- rebriefs held the first line of each failure an orchestrator's re_brief answered, so a second re_brief on the same
-- first line was refused. A re_brief is now carried out as every other decision is, so the column is renamed decided
-- and emptied. decided holds the reruns, grants and re_briefs orreryd carried out on the task's requests since the
-- build last parked, asked or climbed: a JSON list of each decision's id and key, a sha256 of the decision, the spec the
-- implementer runs under once it is applied, the tasks it waits for, the attempt, the commit the implementer's worktree
-- holds and the request it answers. A decision whose key is any of theirs would send the implementer back exactly as
-- before, so it is handed to the planner instead. '' for none.
ALTER TABLE epic_tasks RENAME COLUMN rebriefs TO decided;
UPDATE epic_tasks SET decided = '';

-- no_verdict counted the judge, review, verifier and test run units in a row that gave no verdict, and the second
-- settled the unit. A unit's no verdict is now compared with the no verdicts the build's current unit gave before it
-- instead, so the count goes and no_verdicts holds them: a JSON list of each no verdict's step or evidence run and its
-- key, a sha256 of the unit, the attempt and spec version, what the unit judged and how it ended, all facts the engine
-- stored. A no verdict whose key is none of theirs reruns the unit; one whose key is one of theirs hands the unit on.
-- '' for none.
ALTER TABLE epic_tasks DROP COLUMN no_verdict;
ALTER TABLE epic_tasks ADD COLUMN no_verdicts TEXT NOT NULL DEFAULT '';

-- +goose Down
-- The count comes back as 00021_task_build.sql defined it, at 0, after the table's last column.
ALTER TABLE epic_tasks DROP COLUMN no_verdicts;
ALTER TABLE epic_tasks ADD COLUMN no_verdict INTEGER NOT NULL DEFAULT 0;
ALTER TABLE epic_tasks RENAME COLUMN decided TO rebriefs;
UPDATE epic_tasks SET rebriefs = '';

-- The reads and writes of a design's captures, diffs, verdicts, landing sentences and strays, in the tables migration 00211
-- creates. Each part of a design is written as a whole, and each read returns its rows in key order: captures in the order
-- they were taken, diffs by capture and sheet, changed regions by key, verdicts by pin and capture, landing sentences by
-- epic and sheet, and strays by position. The lists (the epics of a changed region, the findings of a verdict) are read in
-- their position order.

-- name: DeleteBlueprintCaptures :exec
DELETE FROM blueprint_captures WHERE design = $1;

-- name: InsertBlueprintCapture :exec
INSERT INTO blueprint_captures (design, id, kind, epic, ordinal, commit_sha, time) VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: ListBlueprintCaptures :many
SELECT id, kind, epic, ordinal, commit_sha, time FROM blueprint_captures WHERE design = $1 ORDER BY ordinal, id;

-- name: DeleteBlueprintRestyled :exec
DELETE FROM blueprint_restyled WHERE design = $1;

-- name: DeleteBlueprintDiffChangeEpics :exec
DELETE FROM blueprint_diff_change_epics WHERE design = $1;

-- name: DeleteBlueprintDiffChanges :exec
DELETE FROM blueprint_diff_changes WHERE design = $1;

-- name: DeleteBlueprintDiffs :exec
DELETE FROM blueprint_diffs WHERE design = $1;

-- name: InsertBlueprintDiff :exec
INSERT INTO blueprint_diffs (design, capture, sheet) VALUES ($1, $2, $3);

-- name: InsertBlueprintDiffChange :exec
INSERT INTO blueprint_diff_changes (design, capture, sheet, region, merged) VALUES ($1, $2, $3, $4, $5);

-- name: InsertBlueprintDiffChangeEpic :exec
INSERT INTO blueprint_diff_change_epics (design, capture, sheet, region, position, epic) VALUES ($1, $2, $3, $4, $5, $6);

-- name: InsertBlueprintRestyled :exec
INSERT INTO blueprint_restyled (design, capture, sheet, region, base_picture_hash, tip_picture_hash)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: ListBlueprintDiffs :many
SELECT capture, sheet FROM blueprint_diffs WHERE design = $1 ORDER BY capture, sheet;

-- name: ListBlueprintDiffChanges :many
SELECT capture, sheet, region, merged FROM blueprint_diff_changes WHERE design = $1 ORDER BY capture, sheet, region;

-- name: ListBlueprintDiffChangeEpics :many
SELECT capture, sheet, region, epic FROM blueprint_diff_change_epics WHERE design = $1
ORDER BY capture, sheet, region, position;

-- name: ListBlueprintRestyled :many
SELECT capture, sheet, region, base_picture_hash, tip_picture_hash FROM blueprint_restyled WHERE design = $1
ORDER BY capture, sheet, region;

-- name: DeleteBlueprintVerdictFindings :exec
DELETE FROM blueprint_verdict_findings WHERE design = $1;

-- name: DeleteBlueprintVerdicts :exec
DELETE FROM blueprint_verdicts WHERE design = $1;

-- name: InsertBlueprintVerdict :exec
INSERT INTO blueprint_verdicts (design, pin, capture, outcome) VALUES ($1, $2, $3, $4);

-- name: InsertBlueprintVerdictFinding :exec
INSERT INTO blueprint_verdict_findings (design, pin, capture, position, claim, observed, material)
VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: ListBlueprintVerdicts :many
SELECT pin, capture, outcome FROM blueprint_verdicts WHERE design = $1 ORDER BY pin, capture;

-- name: ListBlueprintVerdictFindings :many
SELECT pin, capture, claim, observed, material FROM blueprint_verdict_findings WHERE design = $1
ORDER BY pin, capture, position;

-- name: DeleteBlueprintLandingSentences :exec
DELETE FROM blueprint_landing_sentences WHERE design = $1;

-- name: InsertBlueprintLandingSentence :exec
INSERT INTO blueprint_landing_sentences (design, epic, sheet, will, did) VALUES ($1, $2, $3, $4, $5);

-- name: ListBlueprintLandingSentences :many
SELECT epic, sheet, will, did FROM blueprint_landing_sentences WHERE design = $1 ORDER BY epic, sheet;

-- name: DeleteBlueprintStrays :exec
DELETE FROM blueprint_strays WHERE design = $1;

-- name: InsertBlueprintStray :exec
INSERT INTO blueprint_strays (design, position, what, epic, raised_to_owner, planner_reason) VALUES ($1, $2, $3, $4, $5, $6);

-- name: ListBlueprintStrays :many
SELECT what, epic, raised_to_owner, planner_reason FROM blueprint_strays WHERE design = $1 ORDER BY position;

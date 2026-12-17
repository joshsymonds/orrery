-- The reads and writes of a design's blueprint sheets, their revisions and regions, and its pins, in the tables migration
-- 00211 creates. A design's sheets are written as a whole, and each read returns its rows in key order: sheets by id,
-- revisions by number, regions by key, and pins by number. The lists (capture refs, judge notes, planned epics) are read
-- in their position order.

-- name: DeleteBlueprintRegionEpics :exec
DELETE FROM blueprint_region_epics WHERE design = $1;

-- name: DeleteBlueprintRegions :exec
DELETE FROM blueprint_regions WHERE design = $1;

-- name: DeleteBlueprintJudgeNotes :exec
DELETE FROM blueprint_judge_notes WHERE design = $1;

-- name: DeleteBlueprintRevisions :exec
DELETE FROM blueprint_revisions WHERE design = $1;

-- name: DeleteBlueprintCaptureLists :exec
DELETE FROM blueprint_capture_lists WHERE design = $1;

-- name: DeleteBlueprintSheets :exec
DELETE FROM blueprint_sheets WHERE design = $1;

-- name: InsertBlueprintSheet :exec
INSERT INTO blueprint_sheets (design, id, kind, family, name, side_effect, captured, capture_artifact_kind)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8);

-- name: InsertBlueprintCaptureList :exec
INSERT INTO blueprint_capture_lists (design, sheet, list, position, value) VALUES ($1, $2, $3, $4, $5);

-- name: InsertBlueprintRevision :exec
INSERT INTO blueprint_revisions (design, sheet, number, sentence, artifact_hash, first_picture_hash, final_picture_hash,
    what_changed, self_check)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9);

-- name: InsertBlueprintJudgeNote :exec
INSERT INTO blueprint_judge_notes (design, sheet, number, position, what, text) VALUES ($1, $2, $3, $4, $5, $6);

-- name: InsertBlueprintRegion :exec
INSERT INTO blueprint_regions (design, sheet, region, place_x, place_y, place_width, place_height, text, disposition,
    wont_build_why, how_checked, unchecked)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12);

-- name: InsertBlueprintRegionEpic :exec
INSERT INTO blueprint_region_epics (design, sheet, region, position, epic) VALUES ($1, $2, $3, $4, $5);

-- name: ListBlueprintSheets :many
SELECT id, kind, family, name, side_effect, captured, capture_artifact_kind
FROM blueprint_sheets WHERE design = $1 ORDER BY id;

-- name: ListBlueprintCaptureLists :many
SELECT sheet, list, value FROM blueprint_capture_lists WHERE design = $1 ORDER BY sheet, list, position;

-- name: ListBlueprintRevisions :many
SELECT sheet, number, sentence, artifact_hash, first_picture_hash, final_picture_hash, what_changed, self_check
FROM blueprint_revisions WHERE design = $1 ORDER BY sheet, number;

-- name: ListBlueprintJudgeNotes :many
SELECT sheet, number, what, text FROM blueprint_judge_notes WHERE design = $1 ORDER BY sheet, number, position;

-- name: ListBlueprintRegions :many
SELECT sheet, region, place_x, place_y, place_width, place_height, text, disposition, wont_build_why, how_checked,
    unchecked
FROM blueprint_regions WHERE design = $1 ORDER BY sheet, region;

-- name: ListBlueprintRegionEpics :many
SELECT sheet, region, epic FROM blueprint_region_epics WHERE design = $1 ORDER BY sheet, region, position;

-- name: DeleteBlueprintPins :exec
DELETE FROM blueprint_pins WHERE design = $1;

-- name: InsertBlueprintPin :exec
INSERT INTO blueprint_pins (design, number, sheet, region, words, requirement, epic, moved_at_revision,
    contract, contract_version, plan_revision)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11);

-- name: ListBlueprintPins :many
SELECT number, sheet, region, words, requirement, epic, moved_at_revision, contract, contract_version, plan_revision
FROM blueprint_pins WHERE design = $1 ORDER BY number;

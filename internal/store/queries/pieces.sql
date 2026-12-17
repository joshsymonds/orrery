-- The reads and writes of the columns migration 00209 adds for Magnum's pieces: a design's description, sigil, area name
-- and place; an epic's short title, description and sigil; a session's code, colour, symbol, place, description and
-- whether the owner wrote its title; an epic question's difference, need key and reversibility; and an evidence
-- capture's design, sheet and kind. Each column is written on its own, so a write moves no other column. An epic's
-- number, colour index and landing are in epics.sql.

-- name: GetDesignPieces :one
SELECT description, sigil, area_name, place FROM designs WHERE id = $1;

-- name: SetDesignDescription :execrows
UPDATE designs SET description = $1 WHERE id = $2;

-- name: SetDesignSigil :execrows
UPDATE designs SET sigil = $1 WHERE id = $2;

-- name: SetDesignAreaName :execrows
UPDATE designs SET area_name = $1 WHERE id = $2;

-- name: SetDesignPlace :execrows
UPDATE designs SET place = $1 WHERE id = $2;

-- name: GetEpicPieces :one
SELECT short_title, description, sigil FROM epics WHERE id = $1;

-- name: SetEpicShortTitle :execrows
UPDATE epics SET short_title = $1 WHERE id = $2;

-- name: SetEpicDescription :execrows
UPDATE epics SET description = $1 WHERE id = $2;

-- name: SetEpicSigil :execrows
UPDATE epics SET sigil = $1 WHERE id = $2;

-- name: GetSessionPieces :one
SELECT code, colour, symbol, place, description, title_by_owner FROM sessions WHERE id = $1;

-- name: SetSessionCode :execrows
UPDATE sessions SET code = $1 WHERE id = $2;

-- name: SetSessionColour :execrows
UPDATE sessions SET colour = $1 WHERE id = $2;

-- name: SetSessionSymbol :execrows
UPDATE sessions SET symbol = $1 WHERE id = $2;

-- name: SetSessionPlace :execrows
UPDATE sessions SET place = $1 WHERE id = $2;

-- name: SetSessionDescription :execrows
UPDATE sessions SET description = $1 WHERE id = $2;

-- name: SetSessionTitleByOwner :execrows
UPDATE sessions SET title_by_owner = $1 WHERE id = $2;

-- name: GetEpicQuestionPieces :one
SELECT difference, need_key, reversibility FROM epic_questions WHERE epic = $1 AND seq = $2;

-- name: SetEpicQuestionDifference :execrows
UPDATE epic_questions SET difference = $1 WHERE epic = $2 AND seq = $3;

-- name: SetEpicQuestionNeedKey :execrows
UPDATE epic_questions SET need_key = $1 WHERE epic = $2 AND seq = $3;

-- name: SetEpicQuestionReversibility :execrows
UPDATE epic_questions SET reversibility = $1 WHERE epic = $2 AND seq = $3;

-- name: GetEvidenceCapturePieces :one
SELECT design, sheet, kind FROM evidence_captures WHERE id = $1;

-- name: SetEvidenceCaptureDesign :execrows
UPDATE evidence_captures SET design = $1 WHERE id = $2;

-- name: SetEvidenceCaptureSheet :execrows
UPDATE evidence_captures SET sheet = $1 WHERE id = $2;

-- name: SetEvidenceCaptureKind :execrows
UPDATE evidence_captures SET kind = $1 WHERE id = $2;

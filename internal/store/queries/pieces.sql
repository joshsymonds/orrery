-- The reads and writes of the columns migration 00209 adds for Magnum's pieces: a design's description, sigil, area name
-- and place; an epic's short title, description and sigil; a session's code, colour, symbol, place, description and
-- whether the owner wrote its title; an epic question's difference, need key and reversibility; and an evidence
-- capture's design, sheet and kind. Each column is written on its own, so a write moves no other column. An epic's
-- number, colour index and landing are in epics.sql.

-- name: GetDesignPieces :one
SELECT description, sigil, area_name, place FROM designs WHERE id = ?;

-- name: SetDesignDescription :execrows
UPDATE designs SET description = ? WHERE id = ?;

-- name: SetDesignSigil :execrows
UPDATE designs SET sigil = ? WHERE id = ?;

-- name: SetDesignAreaName :execrows
UPDATE designs SET area_name = ? WHERE id = ?;

-- name: SetDesignPlace :execrows
UPDATE designs SET place = ? WHERE id = ?;

-- name: GetEpicPieces :one
SELECT short_title, description, sigil FROM epics WHERE id = ?;

-- name: SetEpicShortTitle :execrows
UPDATE epics SET short_title = ? WHERE id = ?;

-- name: SetEpicDescription :execrows
UPDATE epics SET description = ? WHERE id = ?;

-- name: SetEpicSigil :execrows
UPDATE epics SET sigil = ? WHERE id = ?;

-- name: GetSessionPieces :one
SELECT code, colour, symbol, place, description, title_by_owner FROM sessions WHERE id = ?;

-- name: SetSessionCode :execrows
UPDATE sessions SET code = ? WHERE id = ?;

-- name: SetSessionColour :execrows
UPDATE sessions SET colour = ? WHERE id = ?;

-- name: SetSessionSymbol :execrows
UPDATE sessions SET symbol = ? WHERE id = ?;

-- name: SetSessionPlace :execrows
UPDATE sessions SET place = ? WHERE id = ?;

-- name: SetSessionDescription :execrows
UPDATE sessions SET description = ? WHERE id = ?;

-- name: SetSessionTitleByOwner :execrows
UPDATE sessions SET title_by_owner = ? WHERE id = ?;

-- name: GetEpicQuestionPieces :one
SELECT difference, need_key, reversibility FROM epic_questions WHERE epic = ? AND seq = ?;

-- name: SetEpicQuestionDifference :execrows
UPDATE epic_questions SET difference = ? WHERE epic = ? AND seq = ?;

-- name: SetEpicQuestionNeedKey :execrows
UPDATE epic_questions SET need_key = ? WHERE epic = ? AND seq = ?;

-- name: SetEpicQuestionReversibility :execrows
UPDATE epic_questions SET reversibility = ? WHERE epic = ? AND seq = ?;

-- name: GetEvidenceCapturePieces :one
SELECT design, sheet, kind FROM evidence_captures WHERE id = ?;

-- name: SetEvidenceCaptureDesign :execrows
UPDATE evidence_captures SET design = ? WHERE id = ?;

-- name: SetEvidenceCaptureSheet :execrows
UPDATE evidence_captures SET sheet = ? WHERE id = ?;

-- name: SetEvidenceCaptureKind :execrows
UPDATE evidence_captures SET kind = ? WHERE id = ?;

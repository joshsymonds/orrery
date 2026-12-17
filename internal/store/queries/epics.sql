-- The reads and writes of an epic's fixed number, colour index and landing, as migration 00209 adds them. A landing is set
-- once: SetEpicLanding writes it only while it is unset, so a second write leaves the first time in place.

-- name: GetEpicMagnum :one
SELECT number, colour_index, landing FROM epics WHERE id = $1;

-- name: SetEpicNumber :exec
UPDATE epics SET number = $1 WHERE id = $2;

-- name: SetEpicColourIndex :exec
UPDATE epics SET colour_index = $1 WHERE id = $2;

-- name: SetEpicLanding :execrows
UPDATE epics SET landing = $1 WHERE id = $2 AND landing = 0;

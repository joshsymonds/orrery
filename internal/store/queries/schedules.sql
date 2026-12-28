-- name: InsertSchedule :execrows
INSERT INTO project_schedules (id, project_host, project_dir, version, created, due, data)
VALUES ($1, $2, $3, 1, $4, $5, $6) ON CONFLICT DO NOTHING;

-- name: SaveSchedule :execrows
UPDATE project_schedules SET version = version + 1, due = sqlc.arg(due), data = sqlc.arg(data)
WHERE id = sqlc.arg(id) AND version = sqlc.arg(version);

-- name: GetSchedule :one
SELECT * FROM project_schedules WHERE id = $1;

-- name: ScheduleWorktreeDirs :many
SELECT DISTINCT project_dir FROM project_schedules
WHERE project_host = $1 AND project_dir LIKE '%worktrees/%';

-- name: ListSchedules :many
SELECT * FROM project_schedules WHERE project_host = $1 AND project_dir = ANY(sqlc.arg(dirs)::text[])
ORDER BY created DESC, id;

-- name: ListAllSchedules :many
SELECT * FROM project_schedules ORDER BY created DESC, id;

-- name: RecentSchedules :many
SELECT * FROM project_schedules WHERE NOT orrery_internal.schedule_ended(data)
UNION ALL
(SELECT * FROM project_schedules WHERE orrery_internal.schedule_ended(data)
 ORDER BY created DESC, id LIMIT sqlc.arg(recent))
ORDER BY created DESC, id;

-- name: ScheduleIndex :many
SELECT * FROM project_schedules
WHERE sqlc.arg(every_project)::boolean OR (project_host = sqlc.arg(host) AND project_dir = ANY(sqlc.arg(dirs)::text[]))
ORDER BY orrery_internal.schedule_ended(data), created DESC, id
LIMIT sqlc.arg(page_size) OFFSET sqlc.arg(skipped)::bigint;

-- name: ScheduleCount :one
SELECT count(*) FROM project_schedules
WHERE sqlc.arg(every_project)::boolean OR (project_host = sqlc.arg(host) AND project_dir = ANY(sqlc.arg(dirs)::text[]));

-- name: PlannedSchedules :many
SELECT * FROM project_schedules WHERE due > 0 ORDER BY due, id;

-- name: AddScheduleRun :execrows
WITH counted AS (
    UPDATE project_schedules SET runs = runs + 1, version = version + 1, due = sqlc.arg(next_due), data = sqlc.arg(data)
    WHERE id = sqlc.arg(id) RETURNING id, runs
)
INSERT INTO project_schedule_runs (schedule_id, number, session_id, due, started, missed, host, dir, harness, model)
SELECT counted.id, counted.runs, sqlc.arg(session_id), sqlc.arg(run_due), sqlc.arg(started), sqlc.arg(missed),
    sqlc.arg(host), sqlc.arg(dir), sqlc.arg(harness), sqlc.arg(model) FROM counted;

-- name: ListScheduleRuns :many
SELECT runs.*, COALESCE(sessions.title, '')::text AS title, COALESCE(sessions.state, '')::text AS state,
    COALESCE(sessions.reason, '')::text AS reason
FROM project_schedule_runs runs LEFT JOIN sessions ON sessions.id = runs.session_id
WHERE runs.schedule_id = sqlc.arg(schedule_id)
AND (sqlc.arg(before)::bigint = 0 OR runs.number < sqlc.arg(before)::bigint)
ORDER BY runs.number DESC LIMIT sqlc.arg(count);

-- name: LatestScheduleRuns :many
SELECT runs.*, COALESCE(sessions.title, '')::text AS title, COALESCE(sessions.state, '')::text AS state,
    COALESCE(sessions.reason, '')::text AS reason
FROM project_schedules schedules
JOIN project_schedule_runs runs ON runs.schedule_id = schedules.id AND runs.number = schedules.runs
LEFT JOIN sessions ON sessions.id = runs.session_id
WHERE schedules.id = ANY(sqlc.arg(ids)::text[]);

-- name: GetScheduleOfRun :one
SELECT schedules.* FROM project_schedule_runs runs JOIN project_schedules schedules ON schedules.id = runs.schedule_id
WHERE runs.session_id = $1;

-- name: ScheduleRunNumber :one
SELECT number FROM project_schedule_runs WHERE schedule_id = $1 AND session_id = $2;

-- name: PanePlaces :many
SELECT server, dir FROM sessions WHERE kind = '' AND host = $1 AND pane = $2 ORDER BY id;

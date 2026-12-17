-- The open hang items of a repository, which KnownHangs reads for a run's rulings.

-- name: CountOpenHangItems :one
SELECT COUNT(*) FROM failure_items
WHERE repository = sqlc.arg(repository) AND state = 'open' AND kind = sqlc.arg(kind);

-- name: ListOpenHangItems :many
SELECT * FROM failure_items
WHERE repository = sqlc.arg(repository) AND state = 'open' AND kind = sqlc.arg(kind)
ORDER BY (SELECT MAX(created) FROM failure_occurrences WHERE item = failure_items.id) DESC NULLS LAST, id DESC
LIMIT sqlc.arg(items)::bigint;

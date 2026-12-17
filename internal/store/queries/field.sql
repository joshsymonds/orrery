-- The reads and writes of a project directory's field, over the field tables 00212_magnum_field.sql creates. Each table is
-- keyed by dir, the directory the field belongs to.

-- name: SetFieldPlace :exec
INSERT INTO field_places (dir, piece, cell_col, cell_row) VALUES ($1, $2, $3, $4)
ON CONFLICT (dir, piece) DO UPDATE SET cell_col = excluded.cell_col, cell_row = excluded.cell_row;

-- name: GetFieldPlace :one
SELECT cell_col, cell_row FROM field_places WHERE dir = $1 AND piece = $2;

-- name: SetFieldCluster :exec
INSERT INTO field_clusters (dir, id, name, hue, named_by, anchor) VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (dir, id) DO UPDATE SET name = excluded.name, hue = excluded.hue, named_by = excluded.named_by,
    anchor = excluded.anchor;

-- name: GetFieldCluster :one
SELECT name, hue, named_by, anchor FROM field_clusters WHERE dir = $1 AND id = $2;

-- name: ListFieldClusters :many
SELECT id, name, hue, named_by, anchor FROM field_clusters WHERE dir = $1 ORDER BY id;

-- name: DeleteFieldCluster :execrows
DELETE FROM field_clusters WHERE dir = $1 AND id = $2;

-- name: AppendFieldEvent :one
INSERT INTO field_events (dir, time, kind, event) VALUES ($1, $2, $3, $4) RETURNING seq;

-- name: ListFieldEventsAfter :many
SELECT seq, event FROM field_events WHERE dir = $1 AND seq > $2 ORDER BY seq;

-- name: SetFieldLooked :exec
INSERT INTO field_looked (dir, login, seq, at) VALUES ($1, $2, $3, $4)
ON CONFLICT (dir, login) DO UPDATE SET seq = excluded.seq, at = excluded.at;

-- name: GetFieldLooked :one
SELECT seq, at FROM field_looked WHERE dir = $1 AND login = $2;

-- name: SetFieldPieceWords :exec
INSERT INTO field_piece_words (dir, piece, title, description, real_name, title_by) VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (dir, piece) DO UPDATE SET title = excluded.title, description = excluded.description,
    real_name = excluded.real_name, title_by = excluded.title_by;

-- name: GetFieldPieceWords :one
SELECT title, description, real_name, title_by FROM field_piece_words WHERE dir = $1 AND piece = $2;

-- name: SetFieldSuggestion :exec
INSERT INTO field_reorganize (dir, suggestion, position, name, reason, hue, accepted) VALUES ($1, $2, $3, $4, $5, $6, NULL)
ON CONFLICT (dir, suggestion) DO UPDATE SET position = excluded.position, name = excluded.name,
    reason = excluded.reason, hue = excluded.hue;

-- name: DeleteFieldSuggestionMoves :exec
DELETE FROM field_reorganize_moves WHERE dir = $1 AND suggestion = $2;

-- name: AddFieldSuggestionMove :exec
INSERT INTO field_reorganize_moves (dir, suggestion, piece, cell_col, cell_row) VALUES ($1, $2, $3, $4, $5);

-- name: ListFieldSuggestions :many
SELECT suggestion, position, name, reason, hue, accepted FROM field_reorganize WHERE dir = $1 ORDER BY position, suggestion;

-- name: ListFieldSuggestionMoves :many
SELECT suggestion, piece, cell_col, cell_row FROM field_reorganize_moves WHERE dir = $1 ORDER BY suggestion, piece;

-- name: SettleFieldSuggestion :execrows
UPDATE field_reorganize SET accepted = $1 WHERE dir = $2 AND suggestion = $3;

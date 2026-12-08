-- +goose Up
-- The host an evidence capture runs on. An empty host means the capture's epic's host, which every capture stored before
-- this column reads as.
ALTER TABLE evidence_captures ADD COLUMN host TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE evidence_captures DROP COLUMN host;

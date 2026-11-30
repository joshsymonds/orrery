-- +goose Up
-- What a gate's run measured: the CPU time it used, in microseconds, and the peak memory it held, in bytes, for a capture
-- and for a node check. NULL means not measured, so every row from before these columns were added reads as not measured.
ALTER TABLE evidence_captures ADD COLUMN cpu_usec INTEGER;
ALTER TABLE evidence_captures ADD COLUMN peak_bytes INTEGER;
ALTER TABLE epic_node_checks ADD COLUMN cpu_usec INTEGER;
ALTER TABLE epic_node_checks ADD COLUMN peak_bytes INTEGER;

-- +goose Down
ALTER TABLE epic_node_checks DROP COLUMN peak_bytes;
ALTER TABLE epic_node_checks DROP COLUMN cpu_usec;
ALTER TABLE evidence_captures DROP COLUMN peak_bytes;
ALTER TABLE evidence_captures DROP COLUMN cpu_usec;

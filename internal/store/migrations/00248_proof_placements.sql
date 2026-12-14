-- +goose Up
CREATE TABLE proof_placements (
    work_id TEXT NOT NULL,
    generation INTEGER NOT NULL,
    capture TEXT NOT NULL UNIQUE REFERENCES evidence_captures(id),
    checkpoint BLOB NOT NULL,
    PRIMARY KEY (work_id, generation),
    FOREIGN KEY (work_id, generation) REFERENCES proof_runs(work_id, generation)
) WITHOUT ROWID;

-- +goose Down
DROP TABLE proof_placements;

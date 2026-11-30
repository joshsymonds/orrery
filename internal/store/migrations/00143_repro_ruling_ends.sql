-- +goose Up
-- A reproduction judge's undetermined answer is a ruling, and a ruling keeps how its judge's step ended. verdict may be
-- undetermined, beside holds and fails, for a judge that found the reproduction shows neither. step_end is the end its
-- judge's step ended with, '' for a judge that did not start and for a ruling recorded before this column, so a judge that
-- gave no verdict is compared with the one before it by how each ended. repro_rulings is rebuilt with both: the old table
-- is renamed out of the way, the table is created under its name, the rows are copied across with no step end, and the old
-- table is dropped. No trigger, view or foreign key names repro_rulings, so the rename rewrites nothing.
ALTER TABLE repro_rulings RENAME TO repro_rulings_old;

CREATE TABLE repro_rulings (
    epic TEXT NOT NULL,
    repro_check TEXT NOT NULL,
    judge INTEGER NOT NULL,
    step TEXT NOT NULL DEFAULT '',
    verdict TEXT NOT NULL DEFAULT '' CHECK (verdict IN ('', 'holds', 'fails', 'undetermined')),
    reason TEXT NOT NULL DEFAULT '',
    created INTEGER NOT NULL,
    step_end TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (epic, repro_check, judge)
);

INSERT INTO repro_rulings (epic, repro_check, judge, step, verdict, reason, created)
SELECT epic, repro_check, judge, step, verdict, reason, created FROM repro_rulings_old;

DROP TABLE repro_rulings_old;

-- +goose Down
-- repro_rulings is rebuilt as 00117 made it. A ruling judged undetermined keeps no verdict and its reason, and the step
-- ends go.
ALTER TABLE repro_rulings RENAME TO repro_rulings_old;

CREATE TABLE repro_rulings (
    epic TEXT NOT NULL,
    repro_check TEXT NOT NULL,
    judge INTEGER NOT NULL,
    step TEXT NOT NULL DEFAULT '',
    verdict TEXT NOT NULL DEFAULT '' CHECK (verdict IN ('', 'holds', 'fails')),
    reason TEXT NOT NULL DEFAULT '',
    created INTEGER NOT NULL,
    PRIMARY KEY (epic, repro_check, judge)
);

INSERT INTO repro_rulings (epic, repro_check, judge, step, verdict, reason, created)
SELECT epic, repro_check, judge, step, CASE WHEN verdict = 'undetermined' THEN '' ELSE verdict END, reason, created
FROM repro_rulings_old;

DROP TABLE repro_rulings_old;

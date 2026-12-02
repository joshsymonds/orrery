-- +goose Up
-- step_caller_wakes holds the wakes a step with no epic stores for its caller, once per wake id: the step, the wake id,
-- the cause the caller is told and the time the wake was stored. A step with an epic adds its trigger instead, so it has
-- no row here.
CREATE TABLE step_caller_wakes (
    step TEXT NOT NULL,
    wake_id TEXT NOT NULL,
    cause TEXT NOT NULL,
    created INTEGER NOT NULL,
    PRIMARY KEY (step, wake_id)
);

-- +goose Down
-- The table goes, with the wakes it held. Nothing else reads it.
DROP TABLE step_caller_wakes;

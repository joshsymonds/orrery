-- +goose Up
-- contract_row_writes.step is the research or reproduce step a row came from, "" for none. value is the row's value the
-- write left, and rated is 1 when the write set an F row's rating. Every row an existing store holds reads "", "" and 0.
ALTER TABLE contract_row_writes ADD COLUMN step TEXT NOT NULL DEFAULT '';
ALTER TABLE contract_row_writes ADD COLUMN value TEXT NOT NULL DEFAULT '';
ALTER TABLE contract_row_writes ADD COLUMN rated INTEGER NOT NULL DEFAULT 0 CHECK (rated IN (0, 1));
-- design_steps.doing is what a running step is doing now, "" until a step reports it.
ALTER TABLE design_steps ADD COLUMN doing TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE contract_row_writes DROP COLUMN step;
ALTER TABLE contract_row_writes DROP COLUMN value;
ALTER TABLE contract_row_writes DROP COLUMN rated;
ALTER TABLE design_steps DROP COLUMN doing;

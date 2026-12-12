-- +goose Up
-- What a ruling on a grant's run left for the rulings after it. stop_choice is the choice of the ruling that stopped the
-- attempt: rerun, move or stop, '' for an attempt that ended on its own. stop_reason is the reason that ruling gave.
-- no_output is 1 when the stopped attempt's holder left no exit record, so no output was kept. key_lines, stdout and
-- stderr are the key lines and the newest output the attempt kept, as epic_node_checks holds them; a run recorded before
-- this migration reads back with none of them.
ALTER TABLE process_runs ADD COLUMN stop_choice TEXT NOT NULL DEFAULT '';
ALTER TABLE process_runs ADD COLUMN stop_reason TEXT NOT NULL DEFAULT '';
ALTER TABLE process_runs ADD COLUMN no_output INTEGER NOT NULL DEFAULT 0;
ALTER TABLE process_runs ADD COLUMN key_lines TEXT NOT NULL DEFAULT '[]';
ALTER TABLE process_runs ADD COLUMN stdout TEXT NOT NULL DEFAULT '';
ALTER TABLE process_runs ADD COLUMN stderr TEXT NOT NULL DEFAULT '';

-- stopped is the reason of the ruling that ended a node check, '' when none did.
ALTER TABLE epic_node_checks ADD COLUMN stopped TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE epic_node_checks DROP COLUMN stopped;
ALTER TABLE process_runs DROP COLUMN stderr;
ALTER TABLE process_runs DROP COLUMN stdout;
ALTER TABLE process_runs DROP COLUMN key_lines;
ALTER TABLE process_runs DROP COLUMN no_output;
ALTER TABLE process_runs DROP COLUMN stop_reason;
ALTER TABLE process_runs DROP COLUMN stop_choice;

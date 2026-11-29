-- +goose Up
-- A tell records who it is for, so no route is read from its text. audience is owner for a tell the owner is told as a
-- notice and the steerer as a tell event, steerer for one the steerer hears and the owner is told only while no
-- steering session hears the epic, such as a failed planner turn, and none for one routed to no surface, a ref move's
-- tell that carries no park question. A tell stored before this migration was routed by its text, so the rows whose
-- text a ref move's tell takes, and that carry no question, are none, and the rows of a failed planner turn are
-- steerer; every other row is owner.
ALTER TABLE epic_tells ADD COLUMN audience TEXT NOT NULL DEFAULT 'owner' CHECK (audience IN ('owner', 'steerer', 'none'));
UPDATE epic_tells SET audience = 'none'
WHERE question = 0 AND (text GLOB 'T[0-9]* implementer moved *' OR text GLOB 'workflow node * moved *');
UPDATE epic_tells SET audience = 'steerer' WHERE question = 0 AND text GLOB 'planner turn [0-9]* failed: *';

-- Nothing writes a limit notice any more (00132_due_probe.sql), so the notice history keeps no limit key: the rows of
-- limit notices go with the column.
DELETE FROM notice_history WHERE limit_key <> '';
DROP INDEX notice_history_key;
ALTER TABLE notice_history DROP COLUMN limit_key;
CREATE INDEX notice_history_key ON notice_history (host, pane, session, epic, alert, id);

-- +goose Down
-- The deleted limit notice history is not restored.
DROP INDEX notice_history_key;
ALTER TABLE notice_history ADD COLUMN limit_key TEXT NOT NULL DEFAULT '';
CREATE INDEX notice_history_key ON notice_history (host, pane, session, epic, limit_key, alert, id);
ALTER TABLE epic_tells DROP COLUMN audience;

-- +goose Up
-- The tag an epic's release tag step names, whether pushed or found already holding the candidate. '' until such a step
-- passed, so an epic stored before this column was added reads with no tag.
ALTER TABLE epics ADD COLUMN release_tag TEXT NOT NULL DEFAULT '';

-- A design notice's key: the design and exactly one of its parts. Each column is '' on a row that is not about that part,
-- so a pane, session, epic, usage limit or alert notice keeps every design column empty.
ALTER TABLE pending_notices ADD COLUMN design TEXT NOT NULL DEFAULT '';
ALTER TABLE pending_notices ADD COLUMN design_epic TEXT NOT NULL DEFAULT '';
ALTER TABLE pending_notices ADD COLUMN design_contract TEXT NOT NULL DEFAULT '';
ALTER TABLE pending_notices ADD COLUMN design_question TEXT NOT NULL DEFAULT '';
ALTER TABLE pending_notices ADD COLUMN design_step TEXT NOT NULL DEFAULT '';

-- message is the seq of the design's working-conversation event that asks a question or proposes a contract, or 0 when
-- the notice names none. The design columns are as they are on pending_notices.
ALTER TABLE notice_history ADD COLUMN design TEXT NOT NULL DEFAULT '';
ALTER TABLE notice_history ADD COLUMN design_epic TEXT NOT NULL DEFAULT '';
ALTER TABLE notice_history ADD COLUMN design_contract TEXT NOT NULL DEFAULT '';
ALTER TABLE notice_history ADD COLUMN design_question TEXT NOT NULL DEFAULT '';
ALTER TABLE notice_history ADD COLUMN design_step TEXT NOT NULL DEFAULT '';
ALTER TABLE notice_history ADD COLUMN message INTEGER NOT NULL DEFAULT 0;
DROP INDEX notice_history_key;
CREATE INDEX notice_history_key ON notice_history (host, pane, session, epic, limit_key, alert, design, design_epic,
    design_contract, design_question, design_step, id);

-- The design notices already told, keyed by the design part each names, with the unix second each was told. A design
-- part that is not named has '' in its column.
CREATE TABLE design_notices_told (
    design TEXT NOT NULL DEFAULT '',
    epic TEXT NOT NULL DEFAULT '',
    contract TEXT NOT NULL DEFAULT '',
    question TEXT NOT NULL DEFAULT '',
    step TEXT NOT NULL DEFAULT '',
    told INTEGER NOT NULL,
    PRIMARY KEY (design, epic, contract, question, step)
);

-- +goose Down
-- The design notices already told go, and the design columns, the message column and the release tag go with them. The
-- notice history's key index returns to the shape 00108_notice_host.sql defined.
DROP TABLE design_notices_told;
DROP INDEX notice_history_key;
CREATE INDEX notice_history_key ON notice_history (host, pane, session, epic, limit_key, alert, id);
ALTER TABLE notice_history DROP COLUMN message;
ALTER TABLE notice_history DROP COLUMN design_step;
ALTER TABLE notice_history DROP COLUMN design_question;
ALTER TABLE notice_history DROP COLUMN design_contract;
ALTER TABLE notice_history DROP COLUMN design_epic;
ALTER TABLE notice_history DROP COLUMN design;
ALTER TABLE pending_notices DROP COLUMN design_step;
ALTER TABLE pending_notices DROP COLUMN design_question;
ALTER TABLE pending_notices DROP COLUMN design_contract;
ALTER TABLE pending_notices DROP COLUMN design_epic;
ALTER TABLE pending_notices DROP COLUMN design;
ALTER TABLE epics DROP COLUMN release_tag;

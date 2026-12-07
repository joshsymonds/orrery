-- +goose Up
-- host names the orrery host whose pane each send went to, so a read lists one host's sends to a pane. A row stored
-- before this column was added is named with the controller's name when the controller starts, by NameUnhostedPaneRows,
-- since every send stored before then went to a pane of the controller's own. The index on host, pane and at serves that
-- read.
ALTER TABLE pane_sends ADD COLUMN host TEXT NOT NULL DEFAULT '';
DROP INDEX pane_sends_pane_at;
CREATE INDEX pane_sends_host_pane_at ON pane_sends (host, pane, at);

-- +goose Down
DROP INDEX pane_sends_host_pane_at;
ALTER TABLE pane_sends DROP COLUMN host;
CREATE INDEX pane_sends_pane_at ON pane_sends (pane, at);

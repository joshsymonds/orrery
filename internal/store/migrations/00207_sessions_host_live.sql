-- +goose Up
-- Each host's pane sessions, by tmux server, in id order. The index holds only the rows whose kind is empty, the pane
-- sessions a heartbeat syncs, so reading one host's or one server's pane sessions does not scan the engine and step
-- sessions, which are most of the table.
CREATE INDEX sessions_host_live ON sessions (host, server, id) WHERE kind = '';

-- +goose Down
DROP INDEX sessions_host_live;

-- +goose Up
-- Each host's unsettled items in id order. The index holds only the items no Result has settled, so reading a host's
-- unsettled items does not scan the items it has already settled.
CREATE INDEX host_inbox_unsettled ON host_inbox (host, id) WHERE settled IS NULL;

-- +goose Down
DROP INDEX host_inbox_unsettled;

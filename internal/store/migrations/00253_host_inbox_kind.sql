-- +goose Up
-- A host's items of one kind in id order. ListInboxOfKind reads one kind of one host's inbox, and without this index it
-- reads every item of the host and filters by kind. The index keeps the id last, so the items come out in id order
-- without a sort. host_inbox_host_id stays, since the other queries of a host still use it.
CREATE INDEX host_inbox_host_kind_id ON host_inbox (host, kind, id);

-- +goose Down
DROP INDEX host_inbox_host_kind_id;

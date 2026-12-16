-- +goose Up
-- The untaken, unsettled cursor of each follow, by host and kind. PutCursor's ReplaceUntakenCursor searches by host, kind
-- and follow, and host_inbox_host_kind_id constrains only host and kind, so the planner read every untaken item of the
-- kind on the host to find the one cursor. This partial index holds only the items a Take can still send, so the search
-- reads just those, and it is not unique: a follow may have several items once each earlier one is taken or settled.
CREATE INDEX host_inbox_host_kind_follow_untaken ON host_inbox (host, kind, follow)
    WHERE taken IS NULL AND settled IS NULL;

-- +goose Down
DROP INDEX host_inbox_host_kind_follow_untaken;

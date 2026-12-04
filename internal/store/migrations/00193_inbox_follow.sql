-- +goose Up
-- follow names the follow a write or cursor item of a host's inbox belongs to: the id, in decimal, of the follow item
-- that holds the holder's stdout pushes. It is NULL for every other item, a follow item included. The index on host and
-- follow serves the lookup of a follow's cursor, which replaces the one that no Take has sent.
ALTER TABLE host_inbox ADD COLUMN follow TEXT NULL;
CREATE INDEX host_inbox_follow ON host_inbox (host, follow);

-- +goose Down
DROP INDEX host_inbox_follow;
ALTER TABLE host_inbox DROP COLUMN follow;

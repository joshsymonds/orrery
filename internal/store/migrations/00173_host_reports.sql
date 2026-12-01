-- +goose Up
-- The last heartbeat each host reported, one row to a host: heard is the unix second the controller last heard from the
-- host, and heartbeat is the marshaled orrery.fleet.v1.Heartbeat the host sent with it.
CREATE TABLE host_reports (
    host TEXT PRIMARY KEY,
    heard INTEGER NOT NULL,
    heartbeat BLOB NOT NULL
);

-- A host's inbox: the work the controller queued for it, in id order. work is the marshaled orrery.fleet.v1.Work,
-- queued the unix second it was queued, taken the unix second the host took it, and settled the unix second its Result
-- arrived with result, the marshaled orrery.fleet.v1.Result. taken and settled are NULL until they happen.
CREATE TABLE host_inbox (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    host TEXT NOT NULL,
    kind TEXT NOT NULL,
    work BLOB NOT NULL,
    queued INTEGER NOT NULL,
    taken INTEGER NULL,
    settled INTEGER NULL,
    result BLOB NULL
);
CREATE INDEX host_inbox_host_id ON host_inbox (host, id);

-- +goose Down
DROP INDEX host_inbox_host_id;
DROP TABLE host_inbox;
DROP TABLE host_reports;

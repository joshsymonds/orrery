-- +goose Up
-- host_health holds the health messages each host sent, one row per message, numbered by id in the order the controller
-- received them. host is the orrery name of the host. host_time is the host's own clock when it built the message, and
-- received the controller's clock when it stored it, both in unix seconds. health is the marshaled orrery.fleet.v1.Health.
CREATE TABLE host_health (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    host TEXT NOT NULL,
    host_time INTEGER NOT NULL,
    received INTEGER NOT NULL,
    health BLOB NOT NULL
);
CREATE INDEX host_health_host ON host_health (host, id);
CREATE INDEX host_health_received ON host_health (received);

-- +goose Down
-- The table goes, with the health messages it held. Nothing else reads it.
DROP TABLE host_health;

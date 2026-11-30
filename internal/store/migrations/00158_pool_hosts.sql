-- +goose Up
-- Pools are kept per host: the pools of two hosts are two pools, each with its own members, even when they share a name
-- and member names. A grant's member and an owner hold are keyed by the host of the member's pool beside the member's
-- name, so a member of one host's pool is granted and held apart from the member of that name on another host.
--
-- A member row stored before this migration takes the host that its grant's pools JSON gives its pool, which every
-- grant has recorded since 00007_grants.sql, and '' when the JSON names no such pool.
CREATE TABLE grant_members_by_host (
    host TEXT NOT NULL,
    member TEXT NOT NULL,
    grant_id TEXT NOT NULL,
    pool TEXT NOT NULL,
    position INTEGER NOT NULL,
    PRIMARY KEY (host, member)
);

INSERT INTO grant_members_by_host (host, member, grant_id, pool, position)
SELECT
    COALESCE((
        SELECT json_extract(def.value, '$.host')
        FROM grants, json_each(grants.pools) AS def
        WHERE grants.id = grant_members.grant_id AND json_extract(def.value, '$.name') = grant_members.pool
        LIMIT 1
    ), ''),
    member, grant_id, pool, position
FROM grant_members;

DROP TABLE grant_members;
ALTER TABLE grant_members_by_host RENAME TO grant_members;

-- A hold stored before this migration named a member of every host's pool, and is stored with the host ''. orreryd
-- reads such a hold as a hold on the member of each host it serves, and writes it so at its next start
-- (store.Store.NameUnhostedHolds).
CREATE TABLE holds_by_host (
    host TEXT NOT NULL,
    member TEXT NOT NULL,
    since INTEGER NOT NULL,
    PRIMARY KEY (host, member)
);

INSERT INTO holds_by_host (host, member, since) SELECT '', member, since FROM holds;

DROP TABLE holds;
ALTER TABLE holds_by_host RENAME TO holds;

-- +goose Down
-- Members and holds are keyed by name alone again. Of the rows that name one member on several hosts, the first by host
-- is kept.
CREATE TABLE holds_by_name (
    member TEXT PRIMARY KEY,
    since INTEGER NOT NULL
);

INSERT OR IGNORE INTO holds_by_name (member, since) SELECT member, since FROM holds ORDER BY host;

DROP TABLE holds;
ALTER TABLE holds_by_name RENAME TO holds;

CREATE TABLE grant_members_by_name (
    member TEXT PRIMARY KEY,
    grant_id TEXT NOT NULL,
    pool TEXT NOT NULL,
    position INTEGER NOT NULL
);

INSERT OR IGNORE INTO grant_members_by_name (member, grant_id, pool, position)
SELECT member, grant_id, pool, position FROM grant_members ORDER BY host;

DROP TABLE grant_members;
ALTER TABLE grant_members_by_name RENAME TO grant_members;

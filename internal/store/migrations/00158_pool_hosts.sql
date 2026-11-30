-- +goose Up
-- Pools are kept per host: the pools of two hosts are two pools, each with its own members, even when they share a name
-- and member names. A grant's member and an owner hold are keyed by the host of the member's pool beside the member's
-- name, so a member of one host's pool is granted and held apart from the member of that name on another host.
--
-- A member row stored before this migration takes the host that its grant's pools JSON gives its pool, which every
-- grant has recorded since 00007_grants.sql, and '' when the JSON names no such pool.
ALTER TABLE grant_members RENAME TO grant_members_old;
CREATE TABLE grant_members (
    host TEXT NOT NULL,
    member TEXT NOT NULL,
    grant_id TEXT NOT NULL,
    pool TEXT NOT NULL,
    position INTEGER NOT NULL,
    PRIMARY KEY (host, member)
);
INSERT INTO grant_members (host, member, grant_id, pool, position)
    SELECT
        COALESCE((
            SELECT json_extract(def.value, '$.host')
            FROM grants, json_each(grants.pools) AS def
            WHERE grants.id = old.grant_id AND json_extract(def.value, '$.name') = old.pool
            LIMIT 1
        ), ''),
        old.member, old.grant_id, old.pool, old.position
    FROM grant_members_old AS old;
DROP TABLE grant_members_old;

-- A hold stored before this migration named a member of every host's pool, and is stored with the host ''. orreryd
-- reads such a hold as a hold on the member of each host it serves, and writes it so at its next start
-- (store.Store.NameUnhostedHolds).
ALTER TABLE holds RENAME TO holds_old;
CREATE TABLE holds (
    host TEXT NOT NULL,
    member TEXT NOT NULL,
    since INTEGER NOT NULL,
    PRIMARY KEY (host, member)
);
INSERT INTO holds (host, member, since) SELECT '', member, since FROM holds_old;
DROP TABLE holds_old;

-- +goose Down
-- The shapes come back as 00007_grants.sql and 00008_holds.sql defined them, keyed by the member's name alone. Of the
-- rows that name one member on several hosts, the first by host is kept, since the old key has no host to tell them
-- apart.
ALTER TABLE holds RENAME TO holds_old;
CREATE TABLE holds (
    member TEXT PRIMARY KEY,
    since INTEGER NOT NULL
);
INSERT OR IGNORE INTO holds (member, since) SELECT member, since FROM holds_old ORDER BY host;
DROP TABLE holds_old;

ALTER TABLE grant_members RENAME TO grant_members_old;
CREATE TABLE grant_members (
    member TEXT PRIMARY KEY,
    grant_id TEXT NOT NULL,
    pool TEXT NOT NULL,
    position INTEGER NOT NULL
);
INSERT OR IGNORE INTO grant_members (member, grant_id, pool, position)
    SELECT member, grant_id, pool, position FROM grant_members_old ORDER BY host;
DROP TABLE grant_members_old;

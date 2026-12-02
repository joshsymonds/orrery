-- +goose Up
-- A host's inbox item keeps its kind as the number of its orrery.fleet.v1.WorkKind, not as a name, so a kind is read as
-- the Work's kind enum. A row stored before this migration takes the number of its kind name, and 0 (the unspecified
-- kind) for a name no number stands for. owner_epic and owner_seq name the epic_host_calls row, by its epic and seq,
-- that owns the item, and are NULL for an item with no owner. A settled item's row is pruned once it is older than the
-- event retention, and the index on settled serves that delete by age.
--
-- The table is rebuilt, since SQLite cannot change a column's type. Nothing deletes an inbox row before this migration,
-- so the ids the rows keep are the ids the autoincrement would have given.
ALTER TABLE host_inbox RENAME TO host_inbox_old;
CREATE TABLE host_inbox (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    host TEXT NOT NULL,
    kind INTEGER NOT NULL,
    work BLOB NOT NULL,
    queued INTEGER NOT NULL,
    taken INTEGER NULL,
    settled INTEGER NULL,
    result BLOB NULL,
    owner_epic TEXT NULL,
    owner_seq INTEGER NULL
);
INSERT INTO host_inbox (id, host, kind, work, queued, taken, settled, result)
SELECT id, host, CASE kind
    WHEN 'update_orrery' THEN 2
    WHEN 'screen' THEN 3
    WHEN 'conversation' THEN 4
    WHEN 'send_text' THEN 5
    WHEN 'send_keys' THEN 6
    WHEN 'mark_seen' THEN 7
    WHEN 'rename' THEN 8
    WHEN 'pull_queued' THEN 9
    WHEN 'older' THEN 10
    WHEN 'watch_conversation' THEN 11
    WHEN 'check_folder' THEN 12
    ELSE 0
END, work, queued, taken, settled, result
FROM host_inbox_old;
-- An INSERT into an AUTOINCREMENT table records a sequence of 0 even when it copies no rows, which a table that was
-- never written to does not hold. A table with rows keeps the sequence of its largest id, which is not 0, so only the 0
-- goes.
DELETE FROM sqlite_sequence WHERE name = 'host_inbox' AND seq = 0;
DROP TABLE host_inbox_old;
CREATE INDEX host_inbox_host_id ON host_inbox (host, id);
CREATE INDEX host_inbox_settled ON host_inbox (settled);

-- +goose Down
-- The table is rebuilt with its kind as the name each number stands for, and no owner. A number that no kind name
-- stands for, such as one of a host-work kind that is never stored, takes the empty name.
ALTER TABLE host_inbox RENAME TO host_inbox_old;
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
INSERT INTO host_inbox (id, host, kind, work, queued, taken, settled, result)
SELECT id, host, CASE kind
    WHEN 2 THEN 'update_orrery'
    WHEN 3 THEN 'screen'
    WHEN 4 THEN 'conversation'
    WHEN 5 THEN 'send_text'
    WHEN 6 THEN 'send_keys'
    WHEN 7 THEN 'mark_seen'
    WHEN 8 THEN 'rename'
    WHEN 9 THEN 'pull_queued'
    WHEN 10 THEN 'older'
    WHEN 11 THEN 'watch_conversation'
    WHEN 12 THEN 'check_folder'
    ELSE ''
END, work, queued, taken, settled, result
FROM host_inbox_old;
DELETE FROM sqlite_sequence WHERE name = 'host_inbox' AND seq = 0;
DROP TABLE host_inbox_old;
CREATE INDEX host_inbox_host_id ON host_inbox (host, id);

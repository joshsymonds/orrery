-- +goose Up
-- The runnable projection of a held Change. The Plan keeps the immutable
-- history and reasons. Touching this epic-keyed row also wakes the interpreter
-- on an edge-only edit, even when no new Change has been added.
CREATE TABLE delivery_holds (
    epic TEXT PRIMARY KEY REFERENCES epics(id),
    revision INTEGER NOT NULL CHECK (revision > 0),
    predecessors TEXT NOT NULL,
    told TEXT NOT NULL DEFAULT '',
    told_at INTEGER NOT NULL DEFAULT 0,
    generation INTEGER NOT NULL DEFAULT 0
);

-- A current obligation belongs to the Design. Caller marks are per session,
-- so a continuation can pick up the outstanding work without replaying old Plans.
CREATE TABLE delivery_attention (
    contract TEXT PRIMARY KEY REFERENCES delivery_agreements(contract),
    generation INTEGER NOT NULL,
    state TEXT NOT NULL,
    snapshot TEXT NOT NULL,
    words TEXT NOT NULL,
    at INTEGER NOT NULL
);

-- +goose Down
DROP TABLE delivery_attention;
DROP TABLE delivery_holds;

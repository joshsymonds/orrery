-- +goose Up
-- The field tables hold one project directory's field, keyed by dir, the directory the field belongs to: where each piece
-- stands, the clusters the owner named, the events the field has seen, each owner's place in them, the words of each
-- piece, and Reorganize's suggestions. A piece is a conversation, a design or an epic, by its id. Nothing reads or writes
-- these tables yet.

-- Where each piece stands on the field's grid, as column and row, one row per piece.
CREATE TABLE field_places (
    dir TEXT NOT NULL,
    piece TEXT NOT NULL,
    cell_col INTEGER NOT NULL,
    cell_row INTEGER NOT NULL,
    PRIMARY KEY (dir, piece)
);

-- The clusters a field's owner has named or tinted, by a stable id. name and hue are the cluster's name and tint. named_by
-- is the login of the owner who named it, '' while the model named it. anchor is the piece the name was stored against,
-- which keeps the name when the cluster splits. A cluster's pieces are not stored: they follow from where the pieces stand.
CREATE TABLE field_clusters (
    dir TEXT NOT NULL,
    id TEXT NOT NULL,
    name TEXT NOT NULL,
    hue TEXT NOT NULL,
    named_by TEXT NOT NULL DEFAULT '',
    anchor TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (dir, id)
);

-- The events a field has seen, in the order it saw them. seq is the sequence each append returns: it is unique across the
-- store and rises with every append, so a field's reader that has seen up to a seq resumes after it. kind is the event's
-- payload kind, and event is the event's payload as protobuf bytes, with its seq left out, since the seq column holds it.
-- time is when the event happened, in unix seconds. The index serves a read of one directory's events after a seq.
CREATE TABLE field_events (
    seq INTEGER PRIMARY KEY AUTOINCREMENT,
    dir TEXT NOT NULL,
    time INTEGER NOT NULL,
    kind TEXT NOT NULL,
    event BLOB NOT NULL
);
CREATE INDEX field_events_dir_seq ON field_events (dir, seq);

-- The place each owner has looked to in a field: seq is the last event the owner has seen, and at is when he last looked.
CREATE TABLE field_looked (
    dir TEXT NOT NULL,
    login TEXT NOT NULL,
    seq INTEGER NOT NULL,
    at INTEGER NOT NULL,
    PRIMARY KEY (dir, login)
);

-- The words of each piece on the field: its title, its description, the real name it was given, and the login of the owner
-- who edited the title, '' while the model wrote it. An owner's edit keeps the title.
CREATE TABLE field_piece_words (
    dir TEXT NOT NULL,
    piece TEXT NOT NULL,
    title TEXT NOT NULL,
    description TEXT NOT NULL,
    real_name TEXT NOT NULL DEFAULT '',
    title_by TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (dir, piece)
);

-- Reorganize's suggested clusters, one row each at position, with the name, the reason and the tint of each. accepted is
-- NULL while the owner has not decided a suggestion, 1 when he accepted it and 0 when he skipped it.
CREATE TABLE field_reorganize (
    dir TEXT NOT NULL,
    suggestion TEXT NOT NULL,
    position INTEGER NOT NULL,
    name TEXT NOT NULL,
    reason TEXT NOT NULL,
    hue TEXT NOT NULL,
    accepted INTEGER NULL CHECK (accepted IS NULL OR accepted IN (0, 1)),
    PRIMARY KEY (dir, suggestion)
);

-- The place each suggestion would move a piece to, one row for each piece a suggestion moves.
CREATE TABLE field_reorganize_moves (
    dir TEXT NOT NULL,
    suggestion TEXT NOT NULL,
    piece TEXT NOT NULL,
    cell_col INTEGER NOT NULL,
    cell_row INTEGER NOT NULL,
    PRIMARY KEY (dir, suggestion, piece)
);

-- +goose Down
-- The field tables and the index of field_events are dropped, each one 00212_magnum_field.sql creates, restoring the schema
-- of version 211.
DROP TABLE field_reorganize_moves;
DROP TABLE field_reorganize;
DROP TABLE field_piece_words;
DROP TABLE field_looked;
DROP INDEX field_events_dir_seq;
DROP TABLE field_events;
DROP TABLE field_clusters;
DROP TABLE field_places;

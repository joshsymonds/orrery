-- +goose Up
-- failure_items holds the failure ledger's items: each gate failure an epic did not cause, once per repository, keyed
-- by what failed, which is the package, test, file, sign and kind of the failure. description is what the failure
-- said, state is the item's state, and words the words its last state change was made with. created is when the item
-- was first recorded and changed when it last changed.
CREATE TABLE failure_items (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    repository TEXT NOT NULL,
    package TEXT NOT NULL,
    test TEXT NOT NULL,
    file TEXT NOT NULL,
    sign TEXT NOT NULL,
    kind TEXT NOT NULL,
    description TEXT NOT NULL,
    state TEXT NOT NULL,
    words TEXT NOT NULL DEFAULT '',
    created INTEGER NOT NULL,
    changed INTEGER NOT NULL,
    UNIQUE (repository, package, test, file, sign, kind)
);

-- failure_occurrences holds each report of an item, one row per source, so a source that reports the same item twice is
-- recorded once. item is the item reported, epic the epic whose gate reported it, and commit_id the commit it ran on.
-- ruling is what the triage ruled the failure, key_lines the lines that name it and description what it said.
CREATE TABLE failure_occurrences (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    item INTEGER NOT NULL REFERENCES failure_items(id),
    epic TEXT NOT NULL,
    source TEXT NOT NULL,
    commit_id TEXT NOT NULL,
    ruling TEXT NOT NULL,
    key_lines TEXT NOT NULL,
    description TEXT NOT NULL,
    created INTEGER NOT NULL,
    UNIQUE (source, item)
);

-- +goose Down
-- Both tables go, with the failures they held. Nothing else reads them.
DROP TABLE failure_occurrences;
DROP TABLE failure_items;

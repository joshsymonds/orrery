-- +goose Up
-- upkeep_authorizations holds the owner's standing authorizations for a repository's failure ledger: each grant names
-- the words the owner granted it with, granted is when it was granted and revoked when it was revoked, 0 while it is live.
-- revoke_words are the words the owner revoked it with, '' while it is live. A repository has at most one live grant, so
-- the partial unique index on repository holds the live rows to one.
CREATE TABLE upkeep_authorizations (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    repository TEXT NOT NULL,      -- the path the failure ledger keys the ledger by (store.LedgerRepository)
    words TEXT NOT NULL,
    granted INTEGER NOT NULL,
    revoked INTEGER NOT NULL DEFAULT 0,
    revoke_words TEXT NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX upkeep_authorizations_live ON upkeep_authorizations (repository) WHERE revoked = 0;

-- upkeep_epics holds the upkeep epics the drafting pass made, one row for each epic, which is an ordinary epic of the
-- repository. authorization is the upkeep_authorizations row the epic was made under. created is when the epic was made,
-- and settled is when its end was seen, 0 until then, with settled_phase the phase the epic ended in.
CREATE TABLE upkeep_epics (
    epic TEXT PRIMARY KEY,
    repository TEXT NOT NULL,
    authorization INTEGER NOT NULL REFERENCES upkeep_authorizations(id),
    created INTEGER NOT NULL,
    settled INTEGER NOT NULL DEFAULT 0,
    settled_phase TEXT NOT NULL DEFAULT ''
);

-- upkeep_epic_items holds the failure ledger items an upkeep epic was made to fix, one row for each item of an epic.
CREATE TABLE upkeep_epic_items (
    epic TEXT NOT NULL,
    item INTEGER NOT NULL REFERENCES failure_items(id),
    PRIMARY KEY (epic, item)
);

-- upkeep_drafts holds each run of the drafting pass over a repository, one row for each step, with the upkeep
-- authorization it ran under and the mark of the ledger it read. started is when the run began, ended is 0 while it runs
-- and when it ended otherwise, with outcome what it came to and why what says why. outcome is '' while it runs.
CREATE TABLE upkeep_drafts (
    step TEXT PRIMARY KEY,
    repository TEXT NOT NULL,
    authorization INTEGER NOT NULL,
    mark TEXT NOT NULL,
    started INTEGER NOT NULL,
    ended INTEGER NOT NULL DEFAULT 0,
    outcome TEXT NOT NULL DEFAULT '',
    why TEXT NOT NULL DEFAULT ''
);

-- upkeep_set_asides holds the failure ledger items the drafting pass set aside, one row for each item: reason says why,
-- step is the step that set it aside, and at is when.
CREATE TABLE upkeep_set_asides (
    item INTEGER PRIMARY KEY REFERENCES failure_items(id),
    reason TEXT NOT NULL,
    step TEXT NOT NULL,
    at INTEGER NOT NULL
);

-- upkeep_notices holds the notices the upkeep pass routes to the owner, numbered by id. kind is one of the notice kinds,
-- epic names the epic a notice is about, '' for none, and items is a JSON array of the failure item ids it names. text is
-- what the notice says, and at is when it was made. told is 0 until the notice was told to the owner, then when.
CREATE TABLE upkeep_notices (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    repository TEXT NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('draft_failed', 'set_aside', 'epic_created')),
    epic TEXT NOT NULL DEFAULT '',
    items TEXT NOT NULL DEFAULT '[]',
    text TEXT NOT NULL,
    at INTEGER NOT NULL,
    told INTEGER NOT NULL DEFAULT 0
);

-- SQLite cannot alter a CHECK in place, so contract_states is rebuilt with every column 00107_stage_records.sql and
-- 00178_accept_open.sql gave it, its rows copied, each keeping its maker. The maker an upkeep authorization makes a
-- state with is added to the CHECK. Nothing references contract_states and it has no index, so the rebuild is the table
-- alone.
ALTER TABLE contract_states RENAME TO contract_states_before;
CREATE TABLE contract_states (
    contract TEXT NOT NULL REFERENCES contracts (id),
    seq INTEGER NOT NULL,          -- counted from 1
    state TEXT NOT NULL,
    version INTEGER NOT NULL,
    session TEXT NOT NULL,         -- '' for the owner; no reference to sessions
    words TEXT NOT NULL,
    at INTEGER NOT NULL,
    base TEXT NOT NULL DEFAULT '',
    maker TEXT NOT NULL DEFAULT '' CHECK (maker IN ('', 'owner_serve', 'owner_conversation', 'conversation', 'upkeep_authorization')),
    quote TEXT NOT NULL DEFAULT '',
    maker_reason TEXT NOT NULL DEFAULT '',
    delegation TEXT NOT NULL DEFAULT '',
    accepted_open TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (contract, seq)
);
INSERT INTO contract_states (
    contract, seq, state, version, session, words, at, base, maker, quote, maker_reason, delegation, accepted_open
)
SELECT
    contract, seq, state, version, session, words, at, base, maker, quote, maker_reason, delegation, accepted_open
FROM contract_states_before;
DROP TABLE contract_states_before;

-- +goose Down
-- The six upkeep tables go, with the authorizations, drafts, notices and set-asides they hold. The contract_states rebuild
-- is undone the way 00086_amender_makers.sql undoes its own: the table is rebuilt with the CHECK it had before. A state an
-- upkeep authorization made has no maker the old CHECK names, so its row is not copied and the Down fails, which rolls the
-- whole migration back: no contract's record is dropped.
DROP TABLE upkeep_notices;
DROP TABLE upkeep_set_asides;
DROP TABLE upkeep_drafts;
DROP TABLE upkeep_epic_items;
DROP TABLE upkeep_epics;
DROP TABLE upkeep_authorizations;

ALTER TABLE contract_states RENAME TO contract_states_upkeep;
CREATE TABLE contract_states (
    contract TEXT NOT NULL REFERENCES contracts (id),
    seq INTEGER NOT NULL,          -- counted from 1
    state TEXT NOT NULL,
    version INTEGER NOT NULL,
    session TEXT NOT NULL,         -- '' for the owner; no reference to sessions
    words TEXT NOT NULL,
    at INTEGER NOT NULL,
    base TEXT NOT NULL DEFAULT '',
    maker TEXT NOT NULL DEFAULT '' CHECK (maker IN ('', 'owner_serve', 'owner_conversation', 'conversation')),
    quote TEXT NOT NULL DEFAULT '',
    maker_reason TEXT NOT NULL DEFAULT '',
    delegation TEXT NOT NULL DEFAULT '',
    accepted_open TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (contract, seq)
);
INSERT INTO contract_states (
    contract, seq, state, version, session, words, at, base, maker, quote, maker_reason, delegation, accepted_open
)
SELECT
    contract, seq, state, version, session, words, at, base, maker, quote, maker_reason, delegation, accepted_open
FROM contract_states_upkeep;
DROP TABLE contract_states_upkeep;

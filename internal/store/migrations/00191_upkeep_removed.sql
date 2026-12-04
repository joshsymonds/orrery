-- +goose Up
-- failure_items gains the maker of its state and the epic fixing it. fixing_epic is the epic a fixing item is being fixed
-- by, '' for none. maker is who moved the item to its state, '' for none, and takes the makers contract_states takes.
-- maker_quote is the owner's words for owner_conversation, maker_reason the reason a conversation gave, maker_session the
-- session the maker ran in, maker_design the design whose delegation a conversation rests on, and maker_delegation the seq
-- of that delegation in design_delegations, 0 for none. Every item stored before these columns has none, which the
-- defaults keep it so.
ALTER TABLE failure_items ADD COLUMN fixing_epic TEXT NOT NULL DEFAULT '';
ALTER TABLE failure_items ADD COLUMN maker TEXT NOT NULL DEFAULT '' CHECK (maker IN ('', 'owner_serve', 'owner_conversation', 'conversation'));
ALTER TABLE failure_items ADD COLUMN maker_quote TEXT NOT NULL DEFAULT '';
ALTER TABLE failure_items ADD COLUMN maker_reason TEXT NOT NULL DEFAULT '';
ALTER TABLE failure_items ADD COLUMN maker_session TEXT NOT NULL DEFAULT '';
ALTER TABLE failure_items ADD COLUMN maker_design TEXT NOT NULL DEFAULT '';
ALTER TABLE failure_items ADD COLUMN maker_delegation INTEGER NOT NULL DEFAULT 0;

-- An item a drafting step set aside (upkeep_set_asides) goes back to open, its words naming the step and its reason. The
-- set-aside rows are the drafting pass's, so only an item in state set_aside with one moves; changed is left as it was.
UPDATE failure_items SET state = 'open', words = 'upkeep drafting step '
        || (SELECT step FROM upkeep_set_asides WHERE item = failure_items.id)
        || ' had set it aside: '
        || (SELECT reason FROM upkeep_set_asides WHERE item = failure_items.id)
WHERE state = 'set_aside' AND id IN (SELECT item FROM upkeep_set_asides);

-- An item an upkeep epic was made to fix (upkeep_epic_items) is fixing, by that epic, and keeps its words. An item several
-- upkeep epics hold is fixing by the epic whose upkeep_epics row was created last.
UPDATE failure_items SET state = 'fixing', fixing_epic = (
    SELECT ie.epic FROM upkeep_epic_items AS ie
    LEFT JOIN upkeep_epics AS e ON e.epic = ie.epic
    WHERE ie.item = failure_items.id
    ORDER BY e.created DESC, e.rowid DESC, ie.epic DESC
    LIMIT 1)
WHERE id IN (SELECT item FROM upkeep_epic_items);

-- The six upkeep tables go, unarchived: the drafts' reasons are in their contracts' set-aside words, the set-asides' reasons
-- are in the reopened items' words, and the grants are in the design's log.
DROP TABLE upkeep_notices;
DROP TABLE upkeep_set_asides;
DROP TABLE upkeep_drafts;
DROP TABLE upkeep_epic_items;
DROP TABLE upkeep_epics;
DROP TABLE upkeep_authorizations;

-- SQLite cannot alter a CHECK in place, so contract_states is rebuilt with every column it has, its rows copied as they
-- were. Its maker CHECK no longer takes upkeep_authorization, so a state an upkeep authorization made, which 00189 let
-- it hold, is refused by the copy and the Up fails, rolling the whole migration back. Nothing references contract_states
-- and it has no index, so the rebuild is the table alone.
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
FROM contract_states_before;
DROP TABLE contract_states_before;

-- +goose Down
-- The schema before this migration comes back, its six upkeep tables and the index empty, and contract_states with the
-- CHECK that takes upkeep_authorization. The seven failure_items columns go, with the values they held. Only the schema
-- is restored: the rows the Up dropped are not.
CREATE TABLE upkeep_authorizations (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    repository TEXT NOT NULL,      -- the path the failure ledger keys the ledger by (store.LedgerRepository)
    words TEXT NOT NULL,
    granted INTEGER NOT NULL,
    revoked INTEGER NOT NULL DEFAULT 0,
    revoke_words TEXT NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX upkeep_authorizations_live ON upkeep_authorizations (repository) WHERE revoked = 0;

CREATE TABLE upkeep_epics (
    epic TEXT PRIMARY KEY,
    repository TEXT NOT NULL,
    authorization INTEGER NOT NULL REFERENCES upkeep_authorizations(id),
    created INTEGER NOT NULL,
    settled INTEGER NOT NULL DEFAULT 0,
    settled_phase TEXT NOT NULL DEFAULT ''
);

CREATE TABLE upkeep_epic_items (
    epic TEXT NOT NULL,
    item INTEGER NOT NULL REFERENCES failure_items(id),
    PRIMARY KEY (epic, item)
);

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

CREATE TABLE upkeep_set_asides (
    item INTEGER PRIMARY KEY REFERENCES failure_items(id),
    reason TEXT NOT NULL,
    step TEXT NOT NULL,
    at INTEGER NOT NULL
);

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

ALTER TABLE failure_items DROP COLUMN maker_delegation;
ALTER TABLE failure_items DROP COLUMN maker_design;
ALTER TABLE failure_items DROP COLUMN maker_session;
ALTER TABLE failure_items DROP COLUMN maker_reason;
ALTER TABLE failure_items DROP COLUMN maker_quote;
ALTER TABLE failure_items DROP COLUMN maker;
ALTER TABLE failure_items DROP COLUMN fixing_epic;

-- contract_states is rebuilt with the CHECK 00189 gave it, every row copied as it was.
ALTER TABLE contract_states RENAME TO contract_states_base;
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
FROM contract_states_base;
DROP TABLE contract_states_base;

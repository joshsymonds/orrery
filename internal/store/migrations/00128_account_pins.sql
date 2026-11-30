-- +goose Up
-- The account groups, one row each: a group's name is unique, its colour is one of the six the clients draw, and its
-- position is its place in the order the groups are listed in.
CREATE TABLE account_groups (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    colour TEXT NOT NULL CHECK (colour IN ('blue', 'teal', 'green', 'lavender', 'maroon', 'rosewater')),
    position INTEGER NOT NULL
);

-- An account is of one kind. A subscription account holds a token; a billed account names one seat, and holds neither
-- a token nor a key. seat is '' on a subscription account, and group_id is the group the account is in, or '' for none.
-- Every account stored before this migration is a subscription account in no group, with no seat.
ALTER TABLE llm_accounts ADD COLUMN kind TEXT NOT NULL DEFAULT 'subscription' CHECK (kind IN ('subscription', 'billed'));
ALTER TABLE llm_accounts ADD COLUMN seat TEXT NOT NULL DEFAULT '';
ALTER TABLE llm_accounts ADD COLUMN group_id TEXT NOT NULL DEFAULT '';

-- The directory pins, one row each, keyed by the directory a pin holds, with the account a request in that directory
-- uses. created is when the pin was put, in unix seconds.
CREATE TABLE account_pins (
    dir TEXT PRIMARY KEY,
    account TEXT NOT NULL,
    created INTEGER NOT NULL
);

-- The default account, a single row whose id the CHECK holds at 1. account is the id of the account a request uses when
-- no pin holds its directory, and '' is the caller's own login. With no row the default is unset.
CREATE TABLE account_default (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    account TEXT NOT NULL
);

-- A conversation's Claude session is looked up by its id on every request, so the lookup is indexed.
CREATE INDEX sessions_claude_session ON sessions (claude_session);

-- The route contexts carried their accounts. The default context's account becomes the default account, when that
-- context names one, and every other context's account is dropped, since no context routes by account any more.
INSERT INTO account_default (id, account)
SELECT 1, route_contexts.account
FROM route_registry
JOIN route_contexts ON route_contexts.id = route_registry.default_context
WHERE route_registry.id = 1 AND route_contexts.account <> '';
ALTER TABLE route_contexts DROP COLUMN account;

-- +goose Down
-- The route contexts get their account column back, and the default context takes the default account, if one is set.
-- The table is rebuilt, not given a column, so its columns keep their order. Every other context's account comes back
-- empty, as the Up dropped it. The pins, the default and the groups go, and the accounts lose their kind, seat and group.
ALTER TABLE route_contexts RENAME TO route_contexts_old;
CREATE TABLE route_contexts (
    id TEXT PRIMARY KEY,
    default_seat TEXT NOT NULL,
    account TEXT NOT NULL DEFAULT '',
    has_subagents INTEGER NOT NULL DEFAULT 0 CHECK (has_subagents IN (0, 1)),
    subagent_default_seat TEXT NOT NULL DEFAULT ''
);
INSERT INTO route_contexts (id, default_seat, has_subagents, subagent_default_seat)
SELECT id, default_seat, has_subagents, subagent_default_seat FROM route_contexts_old;
DROP TABLE route_contexts_old;
UPDATE route_contexts SET account = COALESCE((SELECT account FROM account_default WHERE id = 1), '')
WHERE id = (SELECT default_context FROM route_registry WHERE id = 1);

DROP INDEX sessions_claude_session;
DROP TABLE account_default;
DROP TABLE account_pins;
ALTER TABLE llm_accounts DROP COLUMN group_id;
ALTER TABLE llm_accounts DROP COLUMN seat;
ALTER TABLE llm_accounts DROP COLUMN kind;
DROP TABLE account_groups;

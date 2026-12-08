-- +goose Up
-- Magnum's columns, added to tables that already hold rows. Each column has a default, so no existing row changes
-- value except the epics the backfill at the end of this migration numbers, colours and dates. Text columns read ''
-- for none, as the store already stores none, and integer columns read 0, so no table is rebuilt.

-- The design's description, its sigil (a drawn mark), the short name of its area and its place in the field.
ALTER TABLE designs ADD COLUMN description TEXT NOT NULL DEFAULT '';
ALTER TABLE designs ADD COLUMN sigil TEXT NOT NULL DEFAULT '';
ALTER TABLE designs ADD COLUMN area_name TEXT NOT NULL DEFAULT '';
ALTER TABLE designs ADD COLUMN place TEXT NOT NULL DEFAULT '';

-- The epic's number is its fixed place within its design, counted from 1 in start order, and 1 for an epic whose
-- contract joined no design. colour_index is its index into the eight hues the field draws, from 0. short_title,
-- description and sigil are as the owner reads the epic. landing is the unix second the epic reached a shipped phase,
-- 0 while it has not shipped.
ALTER TABLE epics ADD COLUMN number INTEGER NOT NULL DEFAULT 0;
ALTER TABLE epics ADD COLUMN colour_index INTEGER NOT NULL DEFAULT 0;
ALTER TABLE epics ADD COLUMN short_title TEXT NOT NULL DEFAULT '';
ALTER TABLE epics ADD COLUMN description TEXT NOT NULL DEFAULT '';
ALTER TABLE epics ADD COLUMN sigil TEXT NOT NULL DEFAULT '';
ALTER TABLE epics ADD COLUMN landing INTEGER NOT NULL DEFAULT 0;

-- A session is a conversation. code is its handle, colour its colour, symbol its glyph, place where it sits in the
-- field and description what it is about. title_by_owner is 1 when the owner wrote its title, 0 when orrery named it.
ALTER TABLE sessions ADD COLUMN code TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN colour TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN symbol TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN place TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN description TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN title_by_owner BOOLEAN NOT NULL DEFAULT 0;

-- An epic question's difference is the one line that says what changes between its choices, need_key names the need it
-- raises, and reversibility is a JSON array with one boolean for each choice, true when that choice can be undone. A
-- question stored before these columns reads '' and '[]'.
ALTER TABLE epic_questions ADD COLUMN difference TEXT NOT NULL DEFAULT '';
ALTER TABLE epic_questions ADD COLUMN need_key TEXT NOT NULL DEFAULT '';
ALTER TABLE epic_questions ADD COLUMN reversibility TEXT NOT NULL DEFAULT '[]';

-- An evidence capture belongs to a design, a sheet of its blueprint and a kind of capture. A capture with no epic keeps
-- epic '' as it always has, and reads '' for each of these.
ALTER TABLE evidence_captures ADD COLUMN design TEXT NOT NULL DEFAULT '';
ALTER TABLE evidence_captures ADD COLUMN sheet TEXT NOT NULL DEFAULT '';
ALTER TABLE evidence_captures ADD COLUMN kind TEXT NOT NULL DEFAULT '';

-- The backfill. A design's contracts are numbered 1, 2, ... in start order, which is their position in the design, and
-- each epic takes its contract's number. An epic whose contract joined no design is 1 of its design of one.
WITH numbered AS (
    SELECT contract, ROW_NUMBER() OVER (PARTITION BY design ORDER BY position, contract) AS number
    FROM design_contracts
)
UPDATE epics SET number = COALESCE((SELECT numbered.number FROM numbered WHERE numbered.contract = epics.id), 1);

-- Each epic's colour index is its number less one, modulo the eight hues, so the first eight in a design each have
-- a hue of their own.
UPDATE epics SET colour_index = (number - 1) % 8;

-- An epic that shipped before this release has landed at the time it reached its shipped phase, the store's one
-- definition of shipped: released, done or closed_shipped. phase_at is that time.
UPDATE epics SET landing = phase_at WHERE phase IN ('released', 'done', 'closed_shipped');

-- The six release-step keys removed with the release kinds pin-flake, update and hosts (59839a507) are stripped from
-- the release steps of every stored contract body: each version, working copy and draft. A body that holds none of
-- them is not rewritten, so it stays byte for byte. A body that holds some is rewritten in SQLite's compact JSON, and
-- reads back as the body it was without those keys. Each recursive step removes the keys of one release step, so a
-- body with n release steps takes n steps.
WITH RECURSIVE stripped(contract, version, step, body) AS (
    SELECT contract, version, 0, body FROM contract_versions
    WHERE CASE WHEN json_valid(body) THEN EXISTS (
        SELECT 1 FROM json_each(body, '$.releaseSteps') AS release_step,
            json_each(release_step.value, '$.params') AS release_param
        WHERE release_param.key IN ('flake', 'input', 'url', 'units', 'package', 'nix')) ELSE 0 END
    UNION ALL
    SELECT contract, version, step + 1, json_remove(body,
        '$.releaseSteps[' || step || '].params.flake', '$.releaseSteps[' || step || '].params.input',
        '$.releaseSteps[' || step || '].params.url', '$.releaseSteps[' || step || '].params.units',
        '$.releaseSteps[' || step || '].params.package', '$.releaseSteps[' || step || '].params.nix')
    FROM stripped WHERE step < json_array_length(body, '$.releaseSteps')
)
UPDATE contract_versions SET body = (
    SELECT stripped.body FROM stripped
    WHERE stripped.contract = contract_versions.contract AND stripped.version = contract_versions.version
    ORDER BY stripped.step DESC LIMIT 1
)
WHERE EXISTS (
    SELECT 1 FROM stripped
    WHERE stripped.contract = contract_versions.contract AND stripped.version = contract_versions.version
);

WITH RECURSIVE stripped(contract, step, body) AS (
    SELECT contract, 0, body FROM contract_working
    WHERE CASE WHEN json_valid(body) THEN EXISTS (
        SELECT 1 FROM json_each(body, '$.releaseSteps') AS release_step,
            json_each(release_step.value, '$.params') AS release_param
        WHERE release_param.key IN ('flake', 'input', 'url', 'units', 'package', 'nix')) ELSE 0 END
    UNION ALL
    SELECT contract, step + 1, json_remove(body,
        '$.releaseSteps[' || step || '].params.flake', '$.releaseSteps[' || step || '].params.input',
        '$.releaseSteps[' || step || '].params.url', '$.releaseSteps[' || step || '].params.units',
        '$.releaseSteps[' || step || '].params.package', '$.releaseSteps[' || step || '].params.nix')
    FROM stripped WHERE step < json_array_length(body, '$.releaseSteps')
)
UPDATE contract_working SET body = (
    SELECT stripped.body FROM stripped
    WHERE stripped.contract = contract_working.contract
    ORDER BY stripped.step DESC LIMIT 1
)
WHERE EXISTS (SELECT 1 FROM stripped WHERE stripped.contract = contract_working.contract);

WITH RECURSIVE stripped(id, step, body) AS (
    SELECT id, 0, body FROM contract_drafts
    WHERE CASE WHEN json_valid(body) THEN EXISTS (
        SELECT 1 FROM json_each(body, '$.releaseSteps') AS release_step,
            json_each(release_step.value, '$.params') AS release_param
        WHERE release_param.key IN ('flake', 'input', 'url', 'units', 'package', 'nix')) ELSE 0 END
    UNION ALL
    SELECT id, step + 1, json_remove(body,
        '$.releaseSteps[' || step || '].params.flake', '$.releaseSteps[' || step || '].params.input',
        '$.releaseSteps[' || step || '].params.url', '$.releaseSteps[' || step || '].params.units',
        '$.releaseSteps[' || step || '].params.package', '$.releaseSteps[' || step || '].params.nix')
    FROM stripped WHERE step < json_array_length(body, '$.releaseSteps')
)
UPDATE contract_drafts SET body = (
    SELECT stripped.body FROM stripped
    WHERE stripped.id = contract_drafts.id
    ORDER BY stripped.step DESC LIMIT 1
)
WHERE EXISTS (SELECT 1 FROM stripped WHERE stripped.id = contract_drafts.id);

-- +goose Down
-- The columns the migration adds are dropped, restoring the schema of version 206. The backfilled number, colour index
-- and landing go with their columns. The stripped contract bodies stay stripped.
ALTER TABLE evidence_captures DROP COLUMN kind;
ALTER TABLE evidence_captures DROP COLUMN sheet;
ALTER TABLE evidence_captures DROP COLUMN design;
ALTER TABLE epic_questions DROP COLUMN reversibility;
ALTER TABLE epic_questions DROP COLUMN need_key;
ALTER TABLE epic_questions DROP COLUMN difference;
ALTER TABLE sessions DROP COLUMN title_by_owner;
ALTER TABLE sessions DROP COLUMN description;
ALTER TABLE sessions DROP COLUMN place;
ALTER TABLE sessions DROP COLUMN symbol;
ALTER TABLE sessions DROP COLUMN colour;
ALTER TABLE sessions DROP COLUMN code;
ALTER TABLE epics DROP COLUMN landing;
ALTER TABLE epics DROP COLUMN sigil;
ALTER TABLE epics DROP COLUMN description;
ALTER TABLE epics DROP COLUMN short_title;
ALTER TABLE epics DROP COLUMN colour_index;
ALTER TABLE epics DROP COLUMN number;
ALTER TABLE designs DROP COLUMN place;
ALTER TABLE designs DROP COLUMN area_name;
ALTER TABLE designs DROP COLUMN sigil;
ALTER TABLE designs DROP COLUMN description;

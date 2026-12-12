-- +goose Up
-- A pin's requirement belongs to its Design Contract. Keep the source Plan
-- and association; a recut only changes which Change owns the requirement now.
ALTER TABLE blueprint_pins ADD COLUMN contract TEXT NOT NULL DEFAULT '';
ALTER TABLE blueprint_pins ADD COLUMN contract_version INTEGER NOT NULL DEFAULT 0;
ALTER TABLE blueprint_pins ADD COLUMN plan_revision INTEGER NOT NULL DEFAULT 0;

-- Before Plans, a Change and its contract shared an id. Match only an exact
-- membership and requirement. Never infer a parent from a common id like R1,
-- or pick a version when several historical versions contain the requirement.
WITH origins AS (
    SELECT p.design, p.number, p.epic, CASE WHEN COUNT(*) = 1 THEN MIN(v.version) ELSE 0 END AS source_version
    FROM blueprint_pins AS p
    JOIN contract_versions AS v ON v.contract = p.epic
    LEFT JOIN design_contracts AS d ON d.contract = v.contract
    WHERE COALESCE(d.design, v.contract) = p.design AND EXISTS (
        SELECT 1 FROM json_each(CASE WHEN json_valid(v.body) THEN v.body ELSE '{}' END, '$.requirements') AS r
        WHERE CASE WHEN r.type = 'object' THEN json_extract(r.value, '$.id') = p.requirement ELSE 0 END
    )
    GROUP BY p.design, p.number, p.epic
)
UPDATE blueprint_pins SET contract = epic, contract_version = (
    SELECT source_version FROM origins WHERE origins.design = blueprint_pins.design AND origins.number = blueprint_pins.number
) WHERE EXISTS (
    SELECT 1 FROM origins WHERE origins.design = blueprint_pins.design AND origins.number = blueprint_pins.number
);

-- +goose Down
ALTER TABLE blueprint_pins DROP COLUMN plan_revision;
ALTER TABLE blueprint_pins DROP COLUMN contract_version;
ALTER TABLE blueprint_pins DROP COLUMN contract;

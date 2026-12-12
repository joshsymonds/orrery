-- +goose Up
-- One task can own or contribute to several requirements. Keep the links at
-- filing time: a later split can remove a claim from the parent task. Never
-- infer a historical binding from the most recent Plan or the task's position.
CREATE TABLE delivery_proofs (
    run TEXT NOT NULL REFERENCES evidence_runs(id),
    contract TEXT NOT NULL,
    version INTEGER NOT NULL,
    plan INTEGER NOT NULL,
    change_id TEXT NOT NULL,
    task INTEGER NOT NULL,
    requirement TEXT NOT NULL,
    target TEXT NOT NULL,
    PRIMARY KEY (run, requirement),
    FOREIGN KEY (contract, plan, change_id) REFERENCES delivery_changes(contract, revision, change_id),
    FOREIGN KEY (contract, version) REFERENCES contract_versions(contract, version)
);
CREATE INDEX delivery_proofs_by_plan ON delivery_proofs(contract, plan, requirement);

-- Insert in the same transaction as the run, before its capture and judgment.
-- No row for historical runs or for an execution outside its active graph.
-- +goose StatementBegin
CREATE TRIGGER delivery_proof_links AFTER INSERT ON evidence_runs
WHEN EXISTS (SELECT 1 FROM delivery_changes WHERE change_id = NEW.epic)
BEGIN
    INSERT INTO delivery_proofs (run, contract, version, plan, change_id, task, requirement, target)
    SELECT NEW.id, member.contract, member.version, member.revision, member.change_id,
           link.task, link.requirement, COALESCE(json_extract(unit.value, '$.target'), '')
    FROM delivery_changes AS member
    JOIN delivery_plans AS p ON p.contract = member.contract AND p.revision = member.revision
    JOIN json_each(p.body, '$.changes') AS unit ON json_extract(unit.value, '$.id') = member.change_id
    CROSS JOIN (
        SELECT 0 AS task, id AS requirement FROM epic_requirements WHERE epic = NEW.epic AND id = NEW.item
        UNION
        SELECT task, requirement FROM epic_task_requirements WHERE epic = NEW.epic AND 'T' || task = NEW.item
        UNION
        SELECT task, requirement FROM epic_task_contributes WHERE epic = NEW.epic AND 'T' || task = NEW.item
    ) AS link
    WHERE member.change_id = NEW.epic
      AND member.revision = (SELECT MAX(revision) FROM delivery_plans WHERE contract = member.contract);
END;
-- +goose StatementEnd

-- A judgment keeps the exact delivered set, evidence, citations and reasons
-- considered together. New evidence or a new Plan gets another snapshot.
CREATE TABLE delivery_judgments (
    contract TEXT NOT NULL,
    version INTEGER NOT NULL,
    plan INTEGER NOT NULL,
    snapshot TEXT NOT NULL,
    body TEXT NOT NULL,
    at INTEGER NOT NULL,
    PRIMARY KEY (contract, version, plan, snapshot),
    FOREIGN KEY (contract, plan) REFERENCES delivery_plans(contract, revision),
    FOREIGN KEY (contract, version) REFERENCES contract_versions(contract, version)
);
-- +goose StatementBegin
CREATE TRIGGER delivery_judgments_append_only BEFORE UPDATE ON delivery_judgments
BEGIN
    SELECT RAISE(ABORT, 'delivery judgments are immutable');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER delivery_judgments_no_delete BEFORE DELETE ON delivery_judgments
BEGIN
    SELECT RAISE(ABORT, 'delivery judgments are immutable');
END;
-- +goose StatementEnd

-- +goose Down
DROP TABLE delivery_judgments;
DROP TRIGGER delivery_proof_links;
DROP TABLE delivery_proofs;

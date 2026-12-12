-- +goose Up
-- A design acquires a single delivery agreement when its first Plan is recorded.
-- Standalone contracts are their own design. Historical memberships and states
-- are read in place: an execution is not evidence of an owner's agreement.
CREATE TABLE delivery_agreements (
    design TEXT PRIMARY KEY,
    contract TEXT NOT NULL UNIQUE REFERENCES contracts(id)
);

-- Plan revisions increase across agreement versions. The immutable protobuf JSON
-- records the entire graph, including edge reasons and execution specifications.
CREATE TABLE delivery_plans (
    contract TEXT NOT NULL REFERENCES delivery_agreements(contract),
    revision INTEGER NOT NULL CHECK (revision > 0),
    version INTEGER NOT NULL,
    body TEXT NOT NULL,
    PRIMARY KEY (contract, revision),
    FOREIGN KEY (contract, version) REFERENCES contract_versions(contract, version)
);
CREATE INDEX delivery_plans_version ON delivery_plans(contract, version, revision);

-- Keep every membership, including those removed by a later Plan. The two
-- authorization columns identify the execution's original scope across replans.
CREATE TABLE delivery_changes (
    change_id TEXT NOT NULL,
    contract TEXT NOT NULL,
    revision INTEGER NOT NULL,
    version INTEGER NOT NULL,
    number INTEGER NOT NULL CHECK (number > 0),
    colour_index INTEGER NOT NULL,
    authorized_version INTEGER NOT NULL,
    authorized_plan INTEGER NOT NULL,
    PRIMARY KEY (contract, revision, change_id),
    UNIQUE (contract, revision, number),
    FOREIGN KEY (contract, revision) REFERENCES delivery_plans(contract, revision),
    FOREIGN KEY (contract, version) REFERENCES contract_versions(contract, version)
);
CREATE INDEX delivery_changes_parent ON delivery_changes(change_id, revision);
CREATE INDEX delivery_changes_number ON delivery_changes(contract, number);

-- Each row names the effective version and Plan *after* its decision. An ask
-- keeps its exact proposed replacement separate, even after it is answered.
CREATE TABLE delivery_decisions (
    contract TEXT NOT NULL,
    seq INTEGER NOT NULL,
    action TEXT NOT NULL,
    version INTEGER NOT NULL,
    plan INTEGER NOT NULL,
    actor TEXT NOT NULL,
    session TEXT NOT NULL,
    at INTEGER NOT NULL,
    reason TEXT NOT NULL,
    quote TEXT NOT NULL,
    pending_body TEXT NOT NULL,
    pending_plan TEXT NOT NULL,
    snapshot TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (contract, seq),
    FOREIGN KEY (contract, version) REFERENCES contract_versions(contract, version),
    FOREIGN KEY (contract, plan) REFERENCES delivery_plans(contract, revision)
);

-- Staging and execution share an id namespace. A proposed Change has no
-- execution yet but already has a permanent parent. Keep these checks on the
-- inserts so that other write paths cannot take the id between Plan and Begin.
-- +goose StatementBegin
CREATE TRIGGER delivery_contract_id BEFORE INSERT ON contracts
WHEN EXISTS (SELECT 1 FROM delivery_changes WHERE change_id=NEW.id)
BEGIN
    SELECT RAISE(ABORT, 'id belongs to a planned Change; choose a new contract id');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER delivery_design_id BEFORE INSERT ON designs
WHEN EXISTS (SELECT 1 FROM delivery_changes WHERE change_id=NEW.id)
BEGIN
    SELECT RAISE(ABORT, 'id belongs to a planned Change; choose a new design id');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER delivery_bound_design BEFORE INSERT ON design_contracts
WHEN EXISTS (SELECT 1 FROM delivery_agreements WHERE design=NEW.design AND contract<>NEW.contract)
BEGIN
    SELECT RAISE(ABORT, 'design already has a delivery agreement; revise its Plan or agreement');
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER delivery_bound_design;
DROP TRIGGER delivery_design_id;
DROP TRIGGER delivery_contract_id;
DROP TABLE delivery_decisions;
DROP TABLE delivery_changes;
DROP TABLE delivery_plans;
DROP TABLE delivery_agreements;

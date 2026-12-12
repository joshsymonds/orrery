-- +goose Up
-- Existing Designs retain all their members and decisions. Nothing picks an
-- agreement for an ambiguous history. The delivery controller enters each new
-- Design here at creation, before the first draft or Plan exists.
CREATE TABLE delivery_designs (
    design TEXT PRIMARY KEY REFERENCES designs(id)
);
INSERT INTO delivery_designs (design) SELECT id FROM designs;

-- A proposal consumes its own draft before inserting the member. Neither an
-- outstanding draft of another id nor a historical member can be displaced.
-- +goose StatementBegin
CREATE TRIGGER delivery_single_agreement BEFORE INSERT ON design_contracts
WHEN EXISTS (SELECT 1 FROM delivery_designs WHERE design = NEW.design)
 AND (EXISTS (SELECT 1 FROM design_contracts WHERE design = NEW.design AND contract <> NEW.contract)
   OR EXISTS (SELECT 1 FROM contract_drafts WHERE design = NEW.design AND id <> NEW.contract))
BEGIN
    SELECT RAISE(ABORT, 'design already has a delivery agreement; revise its Plan or agreement');
END;
-- +goose StatementEnd

-- Whole-draft saves and first row writes both use INSERT ... ON CONFLICT,
-- including a move between Designs. Existing historical drafts remain editable.
-- +goose StatementBegin
CREATE TRIGGER delivery_single_draft BEFORE INSERT ON contract_drafts
WHEN NEW.design <> ''
 AND NOT EXISTS (SELECT 1 FROM contract_drafts WHERE design = NEW.design AND id = NEW.id)
 AND (EXISTS (SELECT 1 FROM delivery_agreements WHERE design = NEW.design)
   OR (EXISTS (SELECT 1 FROM delivery_designs WHERE design = NEW.design)
       AND (EXISTS (SELECT 1 FROM design_contracts WHERE design = NEW.design)
         OR EXISTS (SELECT 1 FROM contract_drafts WHERE design = NEW.design))))
BEGIN
    SELECT RAISE(ABORT, 'design already has a delivery agreement; revise its Plan or agreement');
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER delivery_single_draft;
DROP TRIGGER delivery_single_agreement;
DROP TABLE delivery_designs;

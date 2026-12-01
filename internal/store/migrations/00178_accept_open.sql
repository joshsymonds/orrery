-- +goose Up
-- accepted_open is what the owner accepted a contract with open, as a JSON object {items, questions, discovery}: the
-- ledger item ids, the design question seqs and whether the design's discovery was accepted without a counted pass. ''
-- is none, which every state stored before this column holds.
ALTER TABLE contract_states ADD COLUMN accepted_open TEXT NOT NULL DEFAULT '';

-- closed_by is how a design question was closed without an answer: '' for none, or accept when the owner accepted the
-- question open. Every question stored before this column was not closed that way, and the default keeps it so.
ALTER TABLE design_questions ADD COLUMN closed_by TEXT NOT NULL DEFAULT '' CHECK (closed_by IN ('', 'accept'));

-- +goose Down
ALTER TABLE design_questions DROP COLUMN closed_by;
ALTER TABLE contract_states DROP COLUMN accepted_open;

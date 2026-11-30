-- +goose Up
-- The reason a contract starts after the contract an edge names. An edge stored before this column was added has no
-- reason, which is empty.
ALTER TABLE design_edges ADD COLUMN reason TEXT NOT NULL DEFAULT '';

-- The verb of a failure: prevent, reduce, recover or accept, how the epic answers it. A failure stored before this column
-- was added names no verb, which is empty, and its response holds the whole answer.
ALTER TABLE epic_failures ADD COLUMN verb TEXT NOT NULL DEFAULT '';

-- Whether what the owner asked for survives the premise being wrong: 1 when it does, 0 when it cannot, NULL when the
-- contract does not say. A premise stored before this column was added is NULL.
ALTER TABLE epic_premises ADD COLUMN survives INTEGER;

-- +goose Down
-- The reasons, the verbs and the survival flags go.
ALTER TABLE epic_premises DROP COLUMN survives;
ALTER TABLE epic_failures DROP COLUMN verb;
ALTER TABLE design_edges DROP COLUMN reason;

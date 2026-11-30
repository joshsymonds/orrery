-- +goose Up
-- A task integrator round records what it was, as its next rounds compare it: signature names the failing gate, how it
-- ended and the tests or packages it named as failing, or the failing captures, for a merged round whose checks failed,
-- and the step's end kind, the refused checks or that the step did not start, for a round that gave no verdict. It
-- holds no free text, such as gate output, step ids or the model's wording, so two rounds that failed the same way
-- compare equal. A round recorded before this migration has none, and compares equal to no other round, except a round
-- whose step the engine restarted: its step's stored end tells it apart, so it is backfilled with the signature of a
-- restarted round, and the rounds after it pass over it as they pass over a restart recorded since.
ALTER TABLE integrate_rounds ADD COLUMN signature TEXT NOT NULL DEFAULT '';
UPDATE integrate_rounds SET signature = 'end engine_restarted'
WHERE verdict = 'ended' AND signature = ''
  AND step IN (SELECT id FROM steps WHERE end_value = 'engine_restarted');

-- +goose Down
ALTER TABLE integrate_rounds DROP COLUMN signature;

-- +goose Up
-- A gap turn records the stored base the epic held when its gap round started, and the gap's signature then: what the
-- gap was with no free text in it, such as the repeated step's end for a reviewer's gap or the finding and its result
-- for a verifier's or a closure's. A later gap round compares both with every earlier turn of the same gap, so a round
-- that left a gap as it was at the same stored base is no progress. The migration also drops the comment's two-turn rule
-- the table was made with: nothing refuses a gap's later turns. A turn recorded before this migration has neither, and
-- compares equal to no later turn.
ALTER TABLE epic_gap_turns ADD COLUMN base TEXT NOT NULL DEFAULT '';
ALTER TABLE epic_gap_turns ADD COLUMN signature TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE epic_gap_turns DROP COLUMN signature;
ALTER TABLE epic_gap_turns DROP COLUMN base;

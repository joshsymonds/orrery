-- +goose Up
-- epic_parks.state says who answers a park: planner, the planner's to answer, or owner, the owner's to answer when the
-- planner hands it over with hand_over. Every row an existing store holds reads planner: the migration before this one
-- handed every retry_bound park back to the planner, and no other park was answered by the owner.
ALTER TABLE epic_parks ADD COLUMN state TEXT NOT NULL DEFAULT 'planner' CHECK (state IN ('planner', 'owner'));

-- +goose Down
ALTER TABLE epic_parks DROP COLUMN state;

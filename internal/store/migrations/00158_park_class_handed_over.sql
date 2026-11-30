-- +goose Up
-- The park class retry_bound becomes handed_over: a planner park the planner handed to the owner with hand_over, which the
-- owner answers as it answered a retry_bound park. An epic parked retry_bound keeps its owner question under the new name,
-- so it does not read as a planner park. A planner park stored bound waits on a call the planner no longer makes, so it
-- reads as planner, which the planner answers with any action or with hand_over.
UPDATE epics SET park_class = 'handed_over' WHERE park_class = 'retry_bound';
UPDATE epic_parks SET state = 'planner' WHERE state = 'bound';

-- +goose Down
-- The class comes back as retry_bound. A planner park the Up moved from bound stays planner: no park is stored bound any
-- more, so the Down does not restore that state.
UPDATE epics SET park_class = 'retry_bound' WHERE park_class = 'handed_over';

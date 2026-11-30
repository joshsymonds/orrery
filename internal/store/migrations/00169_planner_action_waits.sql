-- +goose Up
-- planner_action_waits holds the spec of each wait action a planner turn returned, keyed by its epic, turn and position as
-- planner_actions keys it: the words the wait waits for, its conditions as a JSON array in until, and its check and max in
-- seconds. Whether the action was taken or refused is planner_actions' state. The row is written with the action, so a
-- pending wait carries its spec until it is carried out.
CREATE TABLE planner_action_waits (
    epic TEXT NOT NULL,
    turn INTEGER NOT NULL,
    position INTEGER NOT NULL,
    words TEXT NOT NULL,
    until TEXT NOT NULL,
    check_every INTEGER NOT NULL,
    max_wait INTEGER NOT NULL,
    PRIMARY KEY (epic, turn, position)
);

-- +goose Down
DROP TABLE planner_action_waits;

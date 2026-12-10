-- +goose Up
-- Each request that an epic take origin's default branch: a planner's take_main action or a call of epic_take_main.
-- seq numbers an epic's requests from 1, path is the path of the node run that carries the request out, and created is
-- when it was asked for. A request is settled once the node run at its path has ended. A row is written with its
-- request and never changed.
CREATE TABLE epic_main_takes (
    epic TEXT NOT NULL,
    seq INTEGER NOT NULL,
    path TEXT NOT NULL,
    created INTEGER NOT NULL,
    PRIMARY KEY (epic, seq)
);

-- +goose Down
DROP TABLE epic_main_takes;

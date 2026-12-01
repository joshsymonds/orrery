-- +goose Up
CREATE TABLE pushed_design_notices (
    design TEXT NOT NULL,
    design_epic TEXT NOT NULL,
    design_contract TEXT NOT NULL,
    design_question TEXT NOT NULL,
    design_step TEXT NOT NULL,
    time INTEGER NOT NULL,
    PRIMARY KEY (design, design_epic, design_contract, design_question, design_step)
);

-- +goose Down
DROP TABLE pushed_design_notices;

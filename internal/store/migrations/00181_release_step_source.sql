-- +goose Up
-- The source each release step was read from: project for a step a project file names, contract for one the contract
-- names. '' is a step stored before sources were kept.
ALTER TABLE epic_release_steps ADD COLUMN source TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE epic_release_steps DROP COLUMN source;

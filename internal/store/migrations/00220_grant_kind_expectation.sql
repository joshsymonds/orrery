-- +goose Up
-- The kind a grant's request ran for, and the expectation the grant was granted with, as JSON. A row stored with a
-- kind has the kind it states, the empty kind for a request with none; a row stored before these columns is NULL in
-- both, which states no kind and no expectation.
ALTER TABLE grants ADD COLUMN kind TEXT;
ALTER TABLE grants ADD COLUMN expectation TEXT;

-- +goose Down
ALTER TABLE grants DROP COLUMN expectation;
ALTER TABLE grants DROP COLUMN kind;

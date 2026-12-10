-- +goose Up
-- The host a grant's client process runs on, as the grant states it. A row stored with a place has the host it states,
-- the empty host for the controller's own; a row stored before this column is NULL, which states no place.
ALTER TABLE grants ADD COLUMN client_host TEXT;

-- +goose Down
ALTER TABLE grants DROP COLUMN client_host;

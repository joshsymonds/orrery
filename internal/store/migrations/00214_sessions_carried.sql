-- +goose Up
-- The write ids of the prompts the session's latest launch carried into its holder, as a JSON array. A launch replaces the
-- list, and '[]' is the empty one. HolderPrompts and HolderPromptsUnanswered list these with the prompts sent after the
-- launch, so a prompt the owner sent that no holder started is delivered by the next holder that carries it.
ALTER TABLE sessions ADD COLUMN carried TEXT NOT NULL DEFAULT '[]';

-- +goose Down
ALTER TABLE sessions DROP COLUMN carried;

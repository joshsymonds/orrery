-- +goose Up
-- Keep the revision even when the last account disappears.
CREATE TABLE usage_account_revision (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    revision INTEGER NOT NULL
);
INSERT INTO usage_account_revision (id, revision) VALUES (1, 1);

-- +goose StatementBegin
CREATE TRIGGER usage_llm_accounts_insert AFTER INSERT ON llm_accounts
BEGIN
    UPDATE usage_account_revision SET revision = revision + 1 WHERE id = 1;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER usage_llm_accounts_update AFTER UPDATE ON llm_accounts
WHEN OLD.id IS NOT NEW.id OR OLD.name IS NOT NEW.name OR OLD.provider IS NOT NEW.provider
    OR OLD.kind IS NOT NEW.kind OR OLD.seat IS NOT NEW.seat
BEGIN
    UPDATE usage_account_revision SET revision = revision + 1 WHERE id = 1;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER usage_llm_accounts_delete AFTER DELETE ON llm_accounts
BEGIN
    UPDATE usage_account_revision SET revision = revision + 1 WHERE id = 1;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER usage_account_default_insert AFTER INSERT ON account_default
WHEN NEW.account != ''
BEGIN
    UPDATE usage_account_revision SET revision = revision + 1 WHERE id = 1;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER usage_account_default_update AFTER UPDATE ON account_default
WHEN OLD.account != NEW.account
BEGIN
    UPDATE usage_account_revision SET revision = revision + 1 WHERE id = 1;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER usage_account_default_delete AFTER DELETE ON account_default
WHEN OLD.account != ''
BEGIN
    UPDATE usage_account_revision SET revision = revision + 1 WHERE id = 1;
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER usage_llm_accounts_insert;
DROP TRIGGER usage_llm_accounts_update;
DROP TRIGGER usage_llm_accounts_delete;
DROP TRIGGER usage_account_default_insert;
DROP TRIGGER usage_account_default_update;
DROP TRIGGER usage_account_default_delete;
DROP TABLE usage_account_revision;

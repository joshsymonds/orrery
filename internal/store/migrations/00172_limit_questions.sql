-- +goose Up
-- A notice whose key names an account is the limit question's notice, keyed by the account and the limit's reset as
-- <account id>@<reset>. Its last push is kept beside the epic and alert pushes, in pushed_account_notices, under that
-- key. Its notice history rows name the account in notice_history.account, and every other row keeps '' there.
ALTER TABLE notice_history ADD COLUMN account TEXT NOT NULL DEFAULT '';

CREATE TABLE pushed_account_notices (
    account_key TEXT PRIMARY KEY,
    time INTEGER NOT NULL
);

-- The owner's answers to the limit questions, one row per account and reset. choice is an account id or 'wait', and
-- answered is the unix second of the answer. The store keeps every column as the caller gives it.
CREATE TABLE account_limit_answers (
    account TEXT NOT NULL,
    reset INTEGER NOT NULL,
    claim TEXT NOT NULL,
    choice TEXT NOT NULL,
    answered INTEGER NOT NULL,
    PRIMARY KEY (account, reset)
);

-- +goose Down
-- The account notices and the answers go. So do the notice history rows that name an account, since a row with no
-- account would read as a notice with no key. Every other row keeps its place.
DELETE FROM notice_history WHERE account <> '';
ALTER TABLE notice_history DROP COLUMN account;
DROP TABLE account_limit_answers;
DROP TABLE pushed_account_notices;

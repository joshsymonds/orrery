-- +goose Up
-- The marks the client sends keep on each message in client_messages. queued is 1 when the receipt says the message is
-- queued, 0 while it is not. A row stored before this column was added reads 0.
ALTER TABLE client_messages ADD COLUMN queued INTEGER NOT NULL DEFAULT 0;

-- begun is when the carry-out of a kind that is not carried out twice began, NULL while it has not begun. A kind that is
-- carried out twice, which dedupes by id, never sets it. A row stored before this column was added reads NULL.
ALTER TABLE client_messages ADD COLUMN begun INTEGER NULL;

-- told is 1 when each written change of the message's state is queued to its device, and 0 while a change is not yet
-- queued. A row stored before this column was added reads 1, since no change of it is waiting.
ALTER TABLE client_messages ADD COLUMN told INTEGER NOT NULL DEFAULT 1;

-- +goose Down
-- The columns the migration adds to client_messages are dropped, restoring the schema of version 202.
ALTER TABLE client_messages DROP COLUMN told;
ALTER TABLE client_messages DROP COLUMN begun;
ALTER TABLE client_messages DROP COLUMN queued;

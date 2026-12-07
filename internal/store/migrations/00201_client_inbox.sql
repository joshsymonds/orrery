-- +goose Up
-- The client inbox's tables. Every table starts empty, and the rows come with the contracts that write them. Times are
-- unix seconds, as host_inbox keeps them.

-- The users the controller serves, by the Tailscale login that names each. created is when the user was first seen.
CREATE TABLE users (
    login TEXT PRIMARY KEY,
    created INTEGER NOT NULL
);

-- The devices that read the inbox, one row per device, with its id, the login of the user it belongs to, its kind and
-- name as the device gives them, when it was created and when it was last seen.
CREATE TABLE devices (
    id TEXT PRIMARY KEY,
    user TEXT NOT NULL,
    kind TEXT NOT NULL,
    name TEXT NOT NULL,
    created INTEGER NOT NULL,
    last_seen INTEGER NOT NULL
);

-- The items queued for each device, one row per item, in id order, which is the order a Take reads them. kind is alert,
-- cleared or receipt, and item is the item's content as the store keeps it. queued is when the item was queued, and
-- settled is when the device settled it, NULL while the item is unsettled. The partial index serves a device's read of
-- its unsettled items, in id order.
CREATE TABLE device_inbox (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    device TEXT NOT NULL,
    kind TEXT NOT NULL,
    item TEXT NOT NULL,
    queued INTEGER NOT NULL,
    settled INTEGER NULL
);
CREATE INDEX device_inbox_device_id ON device_inbox (device, id) WHERE settled IS NULL;

-- The messages a device sent the controller, one row per message, under the id the device gave it. device_seq is the
-- device's own sequence number for the message, unique per device. kind and target say what the message is and what it
-- is about, and body is its content as sent. received is when the controller received it. state is the message's state,
-- and state_at is when it entered that state. code and reason say why it is in that state, '' for neither. work is the id
-- of the host_inbox row the message queued, NULL when it queued none.
CREATE TABLE client_messages (
    id TEXT PRIMARY KEY,
    device TEXT NOT NULL,
    device_seq INTEGER NOT NULL,
    kind TEXT NOT NULL,
    target TEXT NOT NULL,
    body BLOB NOT NULL,
    received INTEGER NOT NULL,
    state TEXT NOT NULL,
    state_at INTEGER NOT NULL,
    code TEXT NOT NULL DEFAULT '',
    reason TEXT NOT NULL DEFAULT '',
    work INTEGER NULL,
    UNIQUE (device, device_seq)
);

-- A device's acks of an alert, one row per alert and device: delivered is when the device received the alert, and seen
-- is when the device showed it to the user. Each is NULL until that happens.
CREATE TABLE alert_acks (
    alert TEXT NOT NULL,
    device TEXT NOT NULL,
    delivered INTEGER NULL,
    seen INTEGER NULL,
    PRIMARY KEY (alert, device)
);

-- The pushes of an alert to a device's endpoint, one row per alert, device and endpoint. published is when the push was
-- published, and accepted is when the endpoint accepted it, NULL while it has not.
CREATE TABLE alert_pushes (
    alert TEXT NOT NULL,
    device TEXT NOT NULL,
    endpoint TEXT NOT NULL,
    published INTEGER NOT NULL,
    accepted INTEGER NULL,
    PRIMARY KEY (alert, device, endpoint)
);

-- A device's acks of a conversation's transcript, one row per device, conversation and transcript: seq is the sequence
-- number the device acked through, and at is when it acked.
CREATE TABLE conversation_acks (
    device TEXT NOT NULL,
    conversation TEXT NOT NULL,
    transcript TEXT NOT NULL,
    seq INTEGER NOT NULL,
    at INTEGER NOT NULL,
    PRIMARY KEY (device, conversation, transcript)
);

-- alert_id is the id of the alert a notice is about, '' for a notice about none. user is the login the notice is for, ''
-- for none. quiet is whether the notice is quiet, as pending_notices.silent marks a notice. cleared is the unix second the
-- alert the notice is about was cleared, 0 while it is not, and cleared_reason is why it was cleared. A row stored before
-- these columns were added reads their defaults.
ALTER TABLE notice_history ADD COLUMN alert_id TEXT NOT NULL DEFAULT '';
ALTER TABLE notice_history ADD COLUMN user TEXT NOT NULL DEFAULT '';
ALTER TABLE notice_history ADD COLUMN quiet BOOLEAN NOT NULL DEFAULT 0;
ALTER TABLE notice_history ADD COLUMN cleared INTEGER NOT NULL DEFAULT 0;
ALTER TABLE notice_history ADD COLUMN cleared_reason TEXT NOT NULL DEFAULT '';

-- alert_id is the id of the alert a pending notice is about, '' for a notice about none, as notice_history.alert_id.
ALTER TABLE pending_notices ADD COLUMN alert_id TEXT NOT NULL DEFAULT '';

-- message is the message a send to a pane carries, '' for a send that carries none. A send stored before this column was
-- added reads ''.
ALTER TABLE pane_sends ADD COLUMN message TEXT NOT NULL DEFAULT '';

-- +goose Down
-- The client inbox's tables and index go, and the columns it added to notice_history, pending_notices and pane_sends are
-- dropped, restoring the schema of version 200.
DROP INDEX device_inbox_device_id;
DROP TABLE conversation_acks;
DROP TABLE alert_pushes;
DROP TABLE alert_acks;
DROP TABLE client_messages;
DROP TABLE device_inbox;
DROP TABLE devices;
DROP TABLE users;
ALTER TABLE pane_sends DROP COLUMN message;
ALTER TABLE pending_notices DROP COLUMN alert_id;
ALTER TABLE notice_history DROP COLUMN cleared_reason;
ALTER TABLE notice_history DROP COLUMN cleared;
ALTER TABLE notice_history DROP COLUMN quiet;
ALTER TABLE notice_history DROP COLUMN user;
ALTER TABLE notice_history DROP COLUMN alert_id;

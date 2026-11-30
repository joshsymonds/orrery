-- +goose Up
-- The host a pane's put-off mark is on: the orrery name of the host that runs the pane, so two hosts' panes with the
-- same id keep two marks. A headless mark has host '', since a session is named by its id alone. A mark stored before
-- the column existed reads as '', and the controller names each such pane mark as its own orrery name when it opens
-- the store (store.Store.NameUnhostedPaneRows), as it names the notice rows of 00108_notice_host.sql.
ALTER TABLE put_off_questions RENAME TO put_off_questions_old;
CREATE TABLE put_off_questions (
    kind TEXT NOT NULL,
    session_id TEXT NOT NULL,
    question TEXT NOT NULL,
    put_off_at INTEGER NOT NULL,
    host TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (kind, host, session_id, question)
);
INSERT INTO put_off_questions (kind, session_id, question, put_off_at, host)
    SELECT kind, session_id, question, put_off_at, '' FROM put_off_questions_old;
DROP TABLE put_off_questions_old;

-- +goose Down
-- The shape comes back as 00066_put_off_questions.sql defined it. A question put off under more than one host is kept
-- once, at its newest time, since the old key has no host to tell the marks apart.
ALTER TABLE put_off_questions RENAME TO put_off_questions_old;
CREATE TABLE put_off_questions (
    kind TEXT NOT NULL,
    session_id TEXT NOT NULL,
    question TEXT NOT NULL,
    put_off_at INTEGER NOT NULL,
    PRIMARY KEY (kind, session_id, question)
);
INSERT INTO put_off_questions (kind, session_id, question, put_off_at)
    SELECT kind, session_id, question, MAX(put_off_at) FROM put_off_questions_old GROUP BY kind, session_id, question;
DROP TABLE put_off_questions_old;

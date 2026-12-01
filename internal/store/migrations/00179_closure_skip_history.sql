-- +goose Up
-- A closure skip is history: each design_closure_skips row that no 'closure skipped' line of its design's log holds is
-- appended to that log as the design's next line, at the row's time and with the row's session. Its words are the reason
-- the skip was given and its ids are none. Its maker is the owner for a skip the owner made through serve or in the
-- conversation, and the conversation for any other. A design whose log already holds a closure skipped line keeps that
-- line alone, so the log holds each skip once. Then the table goes: the log holds what its rows said.
INSERT INTO design_log (design, seq, at, maker, session, what, ids, words)
SELECT skip.design,
       (SELECT COALESCE(MAX(line.seq), 0) + 1 FROM design_log AS line WHERE line.design = skip.design),
       skip.at,
       CASE WHEN skip.maker IN ('owner_serve', 'owner_conversation') THEN 'owner' ELSE 'conversation' END,
       skip.session,
       'closure skipped',
       '[]',
       skip.reason
FROM design_closure_skips AS skip
WHERE NOT EXISTS (
    SELECT 1 FROM design_log AS line WHERE line.design = skip.design AND line.what = 'closure skipped'
);
DROP TABLE design_closure_skips;

-- +goose Down
-- The table comes back empty, as 00106_contract_stage.sql made it. The closure skipped lines the Up wrote stay in the log.
CREATE TABLE design_closure_skips (
    design TEXT PRIMARY KEY,
    reason TEXT NOT NULL,
    maker TEXT NOT NULL CHECK (maker IN ('owner_serve', 'owner_conversation', 'conversation')),
    quote TEXT NOT NULL,
    maker_reason TEXT NOT NULL,
    delegation TEXT NOT NULL,
    session TEXT NOT NULL,         -- a sessions row id; no reference to sessions
    at INTEGER NOT NULL
);

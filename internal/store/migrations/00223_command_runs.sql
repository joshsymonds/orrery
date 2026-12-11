-- +goose Up
-- The command runs: one row for each command `orrery command run` asked orreryd to run. caller is the orrery name of the
-- caller that asked, host the engine host it was asked of, dir the absolute directory on the caller's host the command
-- runs from and repository the repository it is in. argv is the command's own argv and run what is executed, the
-- environment followed by argv, both as JSON arrays. limit_seconds is how long the command may run, in whole seconds.
-- state is queued, running or ended. grant_id, holder and machine are the grant the run was placed on, the holder that
-- launched it and the machine it runs on, '' until it is launched. launched and created are unix milliseconds, NULL when
-- not known. end_state is how the run ended, '' until it ends: exited, limit, stopped, not run or lost. exit is the exit
-- code of a run that exited, reason why it ended, stdout and stderr the kept tails of its two output streams and
-- stdout_from and stderr_from the stream offsets of each tail's first byte. ended is unix milliseconds, NULL until it ends.
CREATE TABLE command_runs (
    id INTEGER PRIMARY KEY,
    caller TEXT NOT NULL,
    host TEXT NOT NULL,
    dir TEXT NOT NULL,
    repository TEXT NOT NULL,
    argv TEXT NOT NULL,
    run TEXT NOT NULL,
    limit_seconds INTEGER NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('queued', 'running', 'ended')),
    grant_id TEXT NOT NULL DEFAULT '',
    holder TEXT NOT NULL DEFAULT '',
    machine TEXT NOT NULL DEFAULT '',
    launched INTEGER,
    created INTEGER,
    end_state TEXT NOT NULL DEFAULT '' CHECK (end_state IN ('', 'exited', 'limit', 'stopped', 'not run', 'lost')),
    exit INTEGER NOT NULL DEFAULT 0,
    reason TEXT NOT NULL DEFAULT '',
    stdout BLOB NOT NULL DEFAULT x'',
    stderr BLOB NOT NULL DEFAULT x'',
    stdout_from INTEGER NOT NULL DEFAULT 0,
    stderr_from INTEGER NOT NULL DEFAULT 0,
    ended INTEGER
);

-- +goose Down
DROP TABLE command_runs;

-- +goose Up
-- A command run's command is recorded as a process run of kind command, so its cost and its size sit with the gates'
-- and captures' runs. SQLite cannot alter a CHECK in place, so process_runs is rebuilt with every column and index it
-- has and 'command' in its kind check, and every row is copied with its id, so process_run_tests still names its runs.
-- The new table is created under another name and renamed once the old one is dropped: renaming the old table first
-- would rewrite process_run_tests' reference to it, which would then name a table that no longer exists.
CREATE TABLE process_runs_new (
    id INTEGER PRIMARY KEY,
    kind TEXT NOT NULL CHECK (kind IN ('step gate', 'node check', 'capture', 'release step', 'implementer command', 'command')),
    repository TEXT NOT NULL DEFAULT '',
    epic TEXT NOT NULL DEFAULT '',
    task TEXT NOT NULL DEFAULT '',
    step TEXT NOT NULL DEFAULT '',
    gate TEXT NOT NULL DEFAULT '',
    round INTEGER NOT NULL DEFAULT 0,
    host TEXT NOT NULL DEFAULT '',
    argv TEXT NOT NULL DEFAULT '[]',
    command TEXT NOT NULL DEFAULT '',
    command_key TEXT NOT NULL DEFAULT '',
    workspace TEXT NOT NULL DEFAULT '',
    revision TEXT NOT NULL DEFAULT '',
    started INTEGER,
    ended INTEGER,
    run_usec INTEGER NOT NULL DEFAULT 0,
    exit INTEGER,
    killed INTEGER,
    cpu_usec INTEGER,
    peak_bytes INTEGER,
    host_load_start REAL,
    host_load_end REAL,
    machine TEXT NOT NULL DEFAULT '',
    machine_instance TEXT NOT NULL DEFAULT '',
    machine_load_start REAL,
    machine_load_end REAL,
    output TEXT NOT NULL DEFAULT '',
    queued_at INTEGER,
    granted_at INTEGER,
    work_usec INTEGER,
    runner TEXT NOT NULL DEFAULT '',
    gpu REAL,
    peak_vram_bytes INTEGER,
    longest_stall_usec INTEGER,
    held_usec INTEGER,
    grant TEXT NOT NULL DEFAULT ''
);

INSERT INTO process_runs_new (
    id, kind, repository, epic, task, step, gate, round, host, argv, command, command_key, workspace, revision, started,
    ended, run_usec, exit, killed, cpu_usec, peak_bytes, host_load_start, host_load_end, machine, machine_instance,
    machine_load_start, machine_load_end, output, queued_at, granted_at, work_usec, runner, gpu, peak_vram_bytes,
    longest_stall_usec, held_usec, grant
)
SELECT
    id, kind, repository, epic, task, step, gate, round, host, argv, command, command_key, workspace, revision, started,
    ended, run_usec, exit, killed, cpu_usec, peak_bytes, host_load_start, host_load_end, machine, machine_instance,
    machine_load_start, machine_load_end, output, queued_at, granted_at, work_usec, runner, gpu, peak_vram_bytes,
    longest_stall_usec, held_usec, grant
FROM process_runs;

DROP TABLE process_runs;
ALTER TABLE process_runs_new RENAME TO process_runs;

CREATE INDEX process_runs_repository_ended ON process_runs (repository, ended);
CREATE INDEX process_runs_repository_argv ON process_runs (repository, argv);
CREATE INDEX process_runs_repository_kind ON process_runs (repository, kind);
CREATE INDEX process_runs_repository_command_key ON process_runs (repository, command_key);

-- +goose Down
-- process_runs goes back to the five kinds it had, so the process runs of kind command go with their tests: no kind
-- names them. Every other row keeps its id, and the table is rebuilt as the Up rebuilt it, with the old kind check.
DELETE FROM process_run_tests WHERE run IN (SELECT id FROM process_runs WHERE kind = 'command');
DELETE FROM process_runs WHERE kind = 'command';

CREATE TABLE process_runs_new (
    id INTEGER PRIMARY KEY,
    kind TEXT NOT NULL CHECK (kind IN ('step gate', 'node check', 'capture', 'release step', 'implementer command')),
    repository TEXT NOT NULL DEFAULT '',
    epic TEXT NOT NULL DEFAULT '',
    task TEXT NOT NULL DEFAULT '',
    step TEXT NOT NULL DEFAULT '',
    gate TEXT NOT NULL DEFAULT '',
    round INTEGER NOT NULL DEFAULT 0,
    host TEXT NOT NULL DEFAULT '',
    argv TEXT NOT NULL DEFAULT '[]',
    command TEXT NOT NULL DEFAULT '',
    command_key TEXT NOT NULL DEFAULT '',
    workspace TEXT NOT NULL DEFAULT '',
    revision TEXT NOT NULL DEFAULT '',
    started INTEGER,
    ended INTEGER,
    run_usec INTEGER NOT NULL DEFAULT 0,
    exit INTEGER,
    killed INTEGER,
    cpu_usec INTEGER,
    peak_bytes INTEGER,
    host_load_start REAL,
    host_load_end REAL,
    machine TEXT NOT NULL DEFAULT '',
    machine_instance TEXT NOT NULL DEFAULT '',
    machine_load_start REAL,
    machine_load_end REAL,
    output TEXT NOT NULL DEFAULT '',
    queued_at INTEGER,
    granted_at INTEGER,
    work_usec INTEGER,
    runner TEXT NOT NULL DEFAULT '',
    gpu REAL,
    peak_vram_bytes INTEGER,
    longest_stall_usec INTEGER,
    held_usec INTEGER,
    grant TEXT NOT NULL DEFAULT ''
);

INSERT INTO process_runs_new (
    id, kind, repository, epic, task, step, gate, round, host, argv, command, command_key, workspace, revision, started,
    ended, run_usec, exit, killed, cpu_usec, peak_bytes, host_load_start, host_load_end, machine, machine_instance,
    machine_load_start, machine_load_end, output, queued_at, granted_at, work_usec, runner, gpu, peak_vram_bytes,
    longest_stall_usec, held_usec, grant
)
SELECT
    id, kind, repository, epic, task, step, gate, round, host, argv, command, command_key, workspace, revision, started,
    ended, run_usec, exit, killed, cpu_usec, peak_bytes, host_load_start, host_load_end, machine, machine_instance,
    machine_load_start, machine_load_end, output, queued_at, granted_at, work_usec, runner, gpu, peak_vram_bytes,
    longest_stall_usec, held_usec, grant
FROM process_runs;

DROP TABLE process_runs;
ALTER TABLE process_runs_new RENAME TO process_runs;

CREATE INDEX process_runs_repository_ended ON process_runs (repository, ended);
CREATE INDEX process_runs_repository_argv ON process_runs (repository, argv);
CREATE INDEX process_runs_repository_kind ON process_runs (repository, kind);
CREATE INDEX process_runs_repository_command_key ON process_runs (repository, command_key);

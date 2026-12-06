-- +goose Up
-- The process run record: one row per finite process run, with what the run was, where it ran and what it measured.
-- kind is one of step gate, node check, capture, release step and implementer command. repository, epic, task, step and
-- gate name what the run belongs to, '' for none. round is the round of the step the run belongs to. host is the engine
-- host that ran the run. argv is the command as a JSON array, '[]' for a run with no argv, which has command instead.
-- command_key is the key of the command in its workspace (the store's CommandKey). started and ended are unix
-- milliseconds, NULL when not known. run_usec is the wall-clock run time in microseconds, 0 when not measured. exit and
-- killed are NULL when the kind lacks them. cpu_usec and peak_bytes are NULL when the run was not measured. The four
-- loads are percents of the host's or the machine's CPUs, NULL when not reported. output is where the run's output is
-- kept.
CREATE TABLE process_runs (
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
    output TEXT NOT NULL DEFAULT ''
);
CREATE INDEX process_runs_repository_ended ON process_runs (repository, ended);
CREATE INDEX process_runs_repository_argv ON process_runs (repository, argv);
CREATE INDEX process_runs_repository_kind ON process_runs (repository, kind);

-- The tests a process run ran, as its report named them: each with its package, its duration in microseconds and its
-- outcome, pass, fail or skip.
CREATE TABLE process_run_tests (
    run INTEGER NOT NULL REFERENCES process_runs (id),
    name TEXT NOT NULL,
    package TEXT NOT NULL DEFAULT '',
    duration_usec INTEGER NOT NULL,
    outcome TEXT NOT NULL CHECK (outcome IN ('pass', 'fail', 'skip'))
);

-- Every gate_costs row becomes a process run, under its id, of its kind as stored, in its project's repository, with its
-- argv, its cost, run time and killed flag, and ended in milliseconds. Its command key is its argv's elements joined by
-- single spaces. Its start, exit, host, loads and machine are not known and stay NULL or empty.
INSERT INTO process_runs (id, kind, repository, argv, command_key, cpu_usec, peak_bytes, run_usec, killed, ended)
SELECT id, kind, project, argv,
    COALESCE((SELECT group_concat(value, ' ') FROM (SELECT value FROM json_each(gate_costs.argv) ORDER BY key)), ''),
    cpu_usec, peak_bytes, run_usec, killed, ended * 1000
FROM gate_costs;

DROP TABLE gate_costs;

-- +goose Down
-- gate_costs comes back as it was at version 194, with the process runs of the four gate kinds that measured a cost, a
-- release step going back as a node check. The rows keep their ids. A run with no killed flag is stored as not killed,
-- and its end is in whole seconds, as gate_costs keeps it.
CREATE TABLE gate_costs (
    id INTEGER PRIMARY KEY,
    project TEXT NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('capture', 'node check', 'step gate')),
    argv TEXT NOT NULL,
    cpu_usec INTEGER NOT NULL,
    peak_bytes INTEGER NOT NULL,
    killed INTEGER NOT NULL,
    ended INTEGER NOT NULL,
    run_usec INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX gate_costs_argv ON gate_costs (project, argv);
CREATE INDEX gate_costs_kind ON gate_costs (project, kind);

INSERT INTO gate_costs (id, project, kind, argv, cpu_usec, peak_bytes, killed, ended, run_usec)
SELECT id, repository, CASE WHEN kind = 'release step' THEN 'node check' ELSE kind END, argv, cpu_usec, peak_bytes,
    COALESCE(killed, 0), COALESCE(ended, started, 0) / 1000, run_usec
FROM process_runs
WHERE kind IN ('capture', 'node check', 'step gate', 'release step') AND cpu_usec IS NOT NULL;

DROP TABLE process_run_tests;
DROP TABLE process_runs;

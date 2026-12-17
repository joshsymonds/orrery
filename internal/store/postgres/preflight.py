"""Inspect a staged SQLite snapshot before one-way import, without controller code."""

import argparse
from collections import Counter
from contextlib import closing
from hashlib import sha256
import json
from pathlib import Path
import re
import sqlite3
import sys

SCHEMA = Path(__file__).resolve().parent.parent / "schema.sql"
VERSION = 256
INVALID = re.compile(r"[\udc80-\udcff]")
JSON_NUL = re.compile(r"(?<!\\)(?:\\\\)*\\u0000")
PROJECTED_JSON = {"events": "payload", "steps": "result", "delivery_plans": "body"}
ORDINALS = frozenset({"evidence_runs", "signal_attempts", "client_messages",
                      "epic_node_runs", "epic_node_checks", "cron_jobs", "delivery_changes"})


GENERATED = frozenset({"events", "prompt_states", "notice_history", "pane_sends",
                       "host_health", "failure_items", "failure_occurrences", "host_inbox",
                       "device_inbox", "field_events", "run_rulings", "command_runs",
                       "process_runs", "proof_writes"})


class IncompatibleSource(Exception):
    """Source cannot be imported without changing stored values or schema."""


def objects(db):
    return {(kind, name): sql for kind, name, sql in db.execute("""
        SELECT type, name, sql FROM sqlite_schema
        WHERE name NOT GLOB 'sqlite_*' AND sql IS NOT NULL ORDER BY type, name""")}


def migrations(db):
    return list(db.execute("""
        SELECT version_id, is_applied FROM goose_db_version ORDER BY id"""))


def check_schema(source, reference):
    want, got = objects(reference), objects(source)
    # Litestream creates these two coordination tables in the replicated file.
    # Their lock and sequence describe SQLite replication, outside controller state.
    for name, ddl in (
        ("_litestream_lock", "CREATE TABLE _litestream_lock (id INTEGER)"),
        ("_litestream_seq", "CREATE TABLE _litestream_seq (id INTEGER PRIMARY KEY, seq INTEGER)"),
    ):
        key = ("table", name)
        if got.get(key) == ddl and key not in want:
            del got[key]
    for key in sorted(want.keys() | got.keys()):
        if got.get(key) != want.get(key):
            raise IncompatibleSource(f"unexpected schema at {key[0]} {key[1]}")
    expected = migrations(reference)
    if max(version for version, _ in expected) != VERSION or migrations(source) != expected:
        raise IncompatibleSource("incompatible migration history")
    return sha256(json.dumps(list(want.items()), separators=(",", ":")).encode()).hexdigest()


def table_columns(reference, table):
    return [(name, kind.upper(), required or pk) for _, name, kind, required, _, pk
            in reference.execute("SELECT * FROM pragma_table_info(?) ORDER BY cid", (table,))]


# These are display copies of prompts and process output. Apply the same
# replacement as the live writer, never to keys, raw evidence or event JSON.
DISPLAY_FIELDS = {
    "sessions": {"first_prompt_text", "latest_reply", "turn_output"},
    "engine_text": {"text"},
    "epic_node_checks": {"stdout", "stderr"},
    "epic_node_runs": {"output"},
    "process_runs": {"stdout", "stderr"},
}


def checked_rows(db, table, columns, order="", repairs=None):
    # Names are from the verified reference. Read text without replacement so
    # malformed UTF-8 is attributed to the right column without leaking a value.
    fields = ", ".join(f'"{name}"' for name, _, _ in columns)
    if table in ORDINALS:
        fields += ", rowid"
        columns = [*columns, ("source_ordinal", "INTEGER", True)]
    for row in db.execute(f'SELECT {fields} FROM "{table}" {order}'):
        for index, ((name, kind, required), value) in enumerate(zip(columns, row, strict=True)):
            if value is None and not required:
                continue
            if kind == "TEXT" and isinstance(value, str):
                if "\x00" not in value and (value.isascii() or not INVALID.search(value)):
                    continue
            elif kind == "INTEGER" and isinstance(value, int):
                continue
            elif kind == "BOOLEAN" and isinstance(value, int) and value in (0, 1):
                continue
            elif kind == "REAL" and isinstance(value, float):
                continue
            elif kind == "BLOB" and isinstance(value, bytes):
                continue
            if (kind == "TEXT" and isinstance(value, (str, bytes))
                    and name in DISPLAY_FIELDS.get(table, ())):
                if isinstance(value, bytes):
                    value = value.decode("utf-8", "surrogateescape")
                clean = re.sub(r"[\udc80-\udcff]+", "\ufffd", value).replace("\x00", "\ufffd")
                row = (*row[:index], clean, *row[index + 1:])
                if repairs is not None:
                    repairs[name] += 1
                continue
            raise IncompatibleSource(f"{table}.{name} cannot be copied as {kind}")
        yield row


def inspect_table(source, reference, table, sequence):
    columns = table_columns(reference, table)
    field = PROJECTED_JSON.get(table)
    payload = next((i for i, col in enumerate(columns) if col[0] == field), None)
    escaped_nuls = 0
    count = 0
    high = sequence.get(table, 0)
    if not isinstance(high, int) or high < 0:
        raise IncompatibleSource(f"{table} has an invalid sequence")
    key = next((i for i, (_, _, kind, _, _, pk) in enumerate(
        reference.execute("SELECT * FROM pragma_table_info(?) ORDER BY cid", (table,)))
        if pk and kind.upper() == "INTEGER"), None)
    if table in ORDINALS:
        key = -1
    repairs = Counter()
    for row in checked_rows(source, table, columns, repairs=repairs):
        count += 1
        if payload is not None and r"\u0000" in row[payload] and JSON_NUL.search(row[payload]):
            escaped_nuls += 1
        if key is not None and table in GENERATED | ORDINALS:
            high = max(high, row[key])
    result = {"count": count, "high": high}
    if repairs:
        result["display_repairs"] = dict(repairs)
    if payload is not None:
        result["escaped_nuls"] = escaped_nuls
    return result


# The proof graph and its execution state reference each other. Preserve
# project pins and activations (configuration), and unrelated evidence.
PROOF_HISTORY_AND_INBOX = frozenset({
    "proof_writes", "proof_records", "proof_links", "proof_outputs", "proof_runs",
    "proof_run_members", "proof_run_consumers", "proof_run_events", "proof_run_results",
    "proof_placements", "proof_stage_progress", "host_inbox",
})


def inspect_source(path, *, clear_proofs_and_inbox=False):
    try:
        # A consolidated backup may retain its WAL header. Opening that copy
        # with mode=ro alone can create an empty WAL and shared-memory file.
        # Never ignore committed pages when the staged source has a WAL.
        sidecars = ("-wal", "-journal", "-shm")
        uri = path.resolve().as_uri() + "?mode=ro"
        if not any(Path(str(path) + suffix).exists() for suffix in sidecars):
            uri += "&immutable=1"
        with closing(sqlite3.connect(uri, uri=True)) as source, \
                closing(sqlite3.connect(":memory:")) as reference:
            reference.executescript(SCHEMA.read_text())
            source.execute("PRAGMA trusted_schema=OFF")
            source.execute("BEGIN")
            fingerprint = check_schema(source, reference)
            if source.execute("PRAGMA integrity_check(1)").fetchone() != ("ok",):
                raise IncompatibleSource("SQLite integrity check failed")
            orphans = Counter(row[0] for row in source.execute("PRAGMA foreign_key_check"))
            sequence = dict(source.execute("SELECT name,seq FROM sqlite_sequence"))
            source.text_factory = lambda data: data.decode("utf-8", "surrogateescape")
            tables, discarded = {}, {}
            for kind, name in objects(reference):
                if kind != "table" or name == "goose_db_version":
                    continue
                if clear_proofs_and_inbox and name in PROOF_HISTORY_AND_INBOX:
                    discarded[name] = source.execute(f'SELECT count(*) FROM "{name}"').fetchone()[0]
                    high = sequence.get(name, 0)
                    if name in GENERATED:
                        high = max(high, source.execute(f'SELECT coalesce(max(rowid),0) FROM "{name}"').fetchone()[0])
                    tables[name] = {"count": 0, "high": high}
                else:
                    tables[name] = inspect_table(source, reference, name, sequence)
            report = {"version": VERSION, "fingerprint": fingerprint, "tables": tables, "orphans": dict(orphans)}
            if clear_proofs_and_inbox:
                if set(discarded) != PROOF_HISTORY_AND_INBOX:
                    raise IncompatibleSource("unexpected proof or inbox schema")
                report["discarded"] = discarded
            return report
    except sqlite3.Error as error:
        raise IncompatibleSource(f"cannot read snapshot ({error.sqlite_errorname})") from None


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("snapshot", type=Path, help="private, staged copy of orrery.db")
    args = parser.parse_args()
    try:
        print(json.dumps(inspect_source(args.snapshot), sort_keys=True, indent=2))
    except IncompatibleSource as error:
        sys.exit(str(error))


if __name__ == "__main__":
    main()

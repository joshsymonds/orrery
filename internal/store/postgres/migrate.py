"""Offline snapshot import and content verification for a private PostgreSQL database."""

import argparse
from contextlib import closing
from hashlib import file_digest, sha256
import json
import os
from pathlib import Path
import sqlite3
import struct
import sys

import psycopg

from preflight import (GENERATED, ORDINALS, SCHEMA, IncompatibleSource, checked_rows, check_schema,
                       inspect_source, table_columns)


BASELINE = Path(__file__).with_name("baseline.sql")


class Refused(Exception):
    """Import or verification stopped before the controller can start."""


def snapshot_hash(path):
    for suffix in ("-wal", "-journal"):
        if Path(str(path) + suffix).exists():
            raise Refused("staged copy has a WAL or journal, consolidate the backup first")
    with path.open("rb") as snapshot:
        return file_digest(snapshot, "sha256").hexdigest()


def digest(rows, copy=None):
    # The column order and types are fixed by the schema fingerprint. Distinct
    # tags and length prefixes preserve NULLs, empty values and binary data.
    checksum = sha256()
    count = 0
    for row in rows:
        if copy is not None:
            copy.write_row(row)
        count += 1
        for value in row:
            if value is None:
                checksum.update(b"N")
            elif isinstance(value, int):
                checksum.update(struct.pack(">cq", b"I", value))
            elif isinstance(value, float):
                checksum.update(struct.pack(">cd", b"F", value))
            else:
                text = isinstance(value, str)
                raw = value.encode() if text else value
                checksum.update(struct.pack(">cQ", b"T" if text else b"B", len(raw)))
                checksum.update(raw)
    return count, checksum.hexdigest()


def layout(ref, table):
    columns = table_columns(ref, table)
    names = [f'"{name}"' for name, _, _ in columns]
    if table in ORDINALS:
        names.append('"source_ordinal"')
    keys = [f'"{row[0]}"' for row in ref.execute(
        "SELECT name FROM pragma_table_info(?) WHERE pk > 0 ORDER BY pk", (table,))]
    # process_run_tests has no primary key. Sort all its fields, preserving duplicates.
    return columns, ", ".join(names), "ORDER BY " + ", ".join(keys or names)


def verify_contents(pg, ref, report):
    expected = {row[0] for row in ref.execute("""
        SELECT name FROM sqlite_schema WHERE type='table'
        AND name NOT GLOB 'sqlite_*' AND name <> 'goose_db_version'""")}
    actual = {row[0] for row in pg.execute("SELECT tablename FROM pg_tables WHERE schemaname='public'")}
    if expected != actual or set(report["tables"]) != expected:
        raise Refused("table inventory mismatch")
    for table in sorted(expected):
        meta = report["tables"][table]
        _, fields, order = layout(ref, table)
        with pg.cursor(name="verify_snapshot") as cur:
            cur.execute(f'SELECT {fields} FROM public."{table}" {order}')
            if digest(cur) != (meta["count"], meta["digest"]):
                raise Refused(f"verification failed for {table}")
    heads = dict(pg.execute("SELECT stream, high FROM orrery_internal.stream_heads"))
    if heads != {name: report["tables"][name]["high"] for name in GENERATED | ORDINALS}:
        raise Refused("stream heads mismatch")
    wanted = {row[0] for row in ref.execute("SELECT name FROM sqlite_schema WHERE type='trigger'")}
    enabled = {row[0] for row in pg.execute("""
        SELECT tgname FROM pg_trigger WHERE NOT tgisinternal AND tgenabled = 'O'""")}
    if not wanted.issubset(enabled):
        raise Refused("missing or disabled triggers")


def verify(pg):
    with pg.transaction(), closing(sqlite3.connect(":memory:")) as ref:
        pg.execute("SET TRANSACTION ISOLATION LEVEL REPEATABLE READ READ ONLY")
        ref.executescript(SCHEMA.read_text())
        if pg.execute("SELECT to_regclass('orrery_internal.import_seal')").fetchone()[0] is None:
            raise Refused("no import seal")
        seal = pg.execute("SELECT report FROM orrery_internal.import_seal").fetchone()
        if not seal:
            raise Refused("missing import seal")
        if seal[0]["fingerprint"] != check_schema(ref, ref):
            raise Refused("source schema fingerprint mismatch")
        verify_contents(pg, ref, seal[0])
        return seal[0]


def import_snapshot(path, pg):
    if not pg.autocommit or pg.info.transaction_status != psycopg.pq.TransactionStatus.IDLE:
        raise Refused("import needs a dedicated idle connection")
    with pg.transaction():
        if pg.info.dbname in ("postgres", "template0", "template1") or not pg.info.host.startswith("/"):
            raise Refused("use a dedicated target over a Unix socket")
        pg.execute("SET LOCAL search_path = public")
        if pg.execute("SELECT current_setting('fsync'), current_setting('full_page_writes')").fetchone() != ("on", "on"):
            raise Refused("target requires fsync and full_page_writes")
        pg.execute("SET LOCAL synchronous_commit = on")
        if pg.execute("""
            SELECT EXISTS (SELECT FROM pg_namespace WHERE nspname !~ '^pg_'
                AND nspname NOT IN ('public', 'information_schema'))
                OR EXISTS (SELECT FROM pg_class WHERE relnamespace='public'::regnamespace)
                OR EXISTS (SELECT FROM pg_proc WHERE pronamespace='public'::regnamespace)
        """).fetchone()[0]:
            raise Refused("target must be a fresh database")
        config = pg.execute("""
            SELECT datcollate, pg_encoding_to_char(encoding)
            FROM pg_database WHERE datname=current_database()
        """).fetchone()
        if config != ("C", "UTF8"):
            raise Refused("target must use C collation and UTF-8")
        before = snapshot_hash(path)
        try:
            report = inspect_source(path)
        except IncompatibleSource as error:
            raise Refused(str(error)) from None
        report["source_sha256"] = before
        # Install the triggers only after the original rows are in place.
        # This avoids synthesizing revisions and replaying historical actions.
        ddl, marker, post = BASELINE.read_text().partition("-- Fresh database seeds")
        if not marker:
            raise Refused("incomplete schema")
        pg.execute(ddl)
        with closing(sqlite3.connect(":memory:")) as ref, closing(sqlite3.connect(
                path.resolve().as_uri() + "?mode=ro&immutable=1", uri=True)) as source:
            ref.executescript(SCHEMA.read_text())
            source.execute("PRAGMA trusted_schema=OFF")
            for table, meta in report["tables"].items():
                columns, fields, order = layout(ref, table)
                with pg.cursor() as cur, cur.copy(f'COPY public."{table}" ({fields}) FROM STDIN') as copy:
                    count, meta["digest"] = digest(checked_rows(source, table, columns, order), copy)
                    if count != meta["count"]:
                        raise Refused(f"source row count changed for {table}")
            pg.execute(post.split("-- Install triggers", 1)[1])
            with pg.cursor() as cur:
                cur.executemany("INSERT INTO orrery_internal.stream_heads VALUES (%s,%s)",
                                [(key, report["tables"][key]["high"]) for key in sorted(GENERATED | ORDINALS)])
            pg.execute(BASELINE.with_name("changes.sql").read_text())
            verify_contents(pg, ref, report)
        if before != snapshot_hash(path):
            raise Refused("snapshot changed during import")
        pg.execute("""
            CREATE TABLE orrery_internal.import_seal (
                singleton BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (singleton),
                report JSONB NOT NULL
            )""")
        pg.execute("INSERT INTO orrery_internal.import_seal (report) VALUES (%s)", (psycopg.types.json.Jsonb(report),))
    return report


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--socket", required=True, type=Path)
    parser.add_argument("--database", required=True)
    parser.add_argument("--role", help="local PostgreSQL peer role")
    action = parser.add_mutually_exclusive_group(required=True)
    action.add_argument("--import-snapshot", type=Path)
    action.add_argument("--verify", action="store_true")
    args = parser.parse_args()
    if not args.socket.is_absolute() or "," in str(args.socket):
        parser.error("provide one absolute Unix socket directory")
    for key in list(os.environ):
        if key.startswith("PG"):
            del os.environ[key]
    try:
        with psycopg.connect(host=str(args.socket), dbname=args.database, user=args.role, autocommit=True) as pg:
            if pg.info.host != str(args.socket) or pg.execute("SELECT inet_server_addr()").fetchone() != (None,):
                raise Refused("expected a local Unix socket")
            report = verify(pg) if args.verify else import_snapshot(args.import_snapshot, pg)
        print(json.dumps(report, sort_keys=True, indent=2))
    except Refused as error:
        sys.exit(str(error))
    except (psycopg.Error, sqlite3.Error, OSError) as error:
        # COPY errors may include the original message or proof in their detail.
        sys.exit(f"{type(error).__name__} during snapshot operation ({getattr(error, 'sqlstate', None)})")


if __name__ == "__main__":
    main()

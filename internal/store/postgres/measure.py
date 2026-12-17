"""Compare hot SQL operations under synchronized proof, fleet and message load.

This is an isolated SQL microbenchmark. It omits controller scheduling, network
delivery, proof graph validation and the UI. The Go measure covers the full
store calls. Keep timing assertions out of the normal test suite.
"""

from collections import defaultdict
from concurrent.futures import ThreadPoolExecutor
from contextlib import contextmanager
import math
from pathlib import Path
import sqlite3
import tempfile
import threading
from time import perf_counter_ns
import unittest

import psycopg

from cluster import Cluster, HERE


class Measure(Cluster):
    def test_sql(self):
        self.sql((HERE / "baseline.sql").read_text())
        self.sql((HERE / "changes.sql").read_text())
        with tempfile.TemporaryDirectory() as tmp:
            self.snapshot = Path(tmp) / "measure.db"
            self.run_load("sqlite")
            self.run_load("postgres")

    def run_load(self, engine):
        start = threading.Barrier(3, timeout=30)
        samples = defaultdict(list)
        serialized = threading.Lock()
        sqlite = engine == "sqlite"

        def record(label, then):
            samples[label].append((perf_counter_ns() - then) / 1e6)

        @contextmanager
        def connect():
            if sqlite:
                conn = sqlite3.connect(self.snapshot, isolation_level=None)
                conn.execute("PRAGMA synchronous=FULL")
            else:
                conn = psycopg.connect(host=self.env["PGHOST"], user="fixture", dbname="postgres",
                                       autocommit=True)
            try:
                def query(sql, args=()):
                    cur = conn.execute(sql if sqlite else sql.replace("?", "%s"), args)
                    return cur.fetchone() if cur.description else None

                @contextmanager
                def write(label):
                    before = perf_counter_ns()
                    if sqlite:
                        serialized.acquire()
                    try:
                        query("BEGIN IMMEDIATE" if sqlite else "BEGIN")
                        held = perf_counter_ns()
                        record(label + ".wait", before)
                        if not sqlite:
                            arm = perf_counter_ns()
                            scope = {"event": "prompt", "fleet": "all"}.get(label, label)
                            query("SELECT orrery_internal.begin_write(?)", (scope,))
                            record(label + ".arm", arm)
                        yield
                        if not sqlite:
                            flush = perf_counter_ns()
                            query("SELECT pg_current_xact_id()::text, orrery_internal.finish_write()")
                            record(label + ".flush", flush)
                        query("COMMIT")
                        record(label + ".hold", held)
                    finally:
                        if sqlite:
                            serialized.release()

                yield conn, query, write
            finally:
                conn.close()

        with connect() as (conn, query, _):
            if sqlite:
                conn.execute("PRAGMA journal_mode=WAL")
                conn.executescript("BEGIN;\n" + (HERE.parent / "schema.sql").read_text() + "\nCOMMIT;")
            else:
                self.assertEqual(query("SELECT current_setting('fsync'),current_setting('synchronous_commit')"),
                                 ("on", "on"))
            if not sqlite:
                query("BEGIN")
                query("SELECT orrery_internal.begin_write()")
            query("INSERT INTO sessions (id,server,pane,kind) VALUES ('s','server','pane','engine')")
            if not sqlite:
                query("SELECT orrery_internal.finish_write()")
                query("COMMIT")

        n = 200

        def interactive():
            with connect() as (_, query, write):
                for i in range(n):
                    start.wait()
                    before = perf_counter_ns()
                    key = str(i)
                    lookup = ("SELECT m.*,h.result FROM client_messages m LEFT JOIN host_inbox h "
                              "ON h.id=m.work AND h.settled IS NOT NULL WHERE m.id=?")
                    check = "SELECT id FROM client_messages WHERE device='web' AND device_seq=?"
                    self.assertIsNone(query(lookup, (key,)))
                    self.assertIsNone(query(check, (i,)))
                    with write("receipt"):
                        if sqlite:
                            self.assertIsNone(query(lookup, (key,)))
                            self.assertIsNone(query(check, (i,)))
                        stream = perf_counter_ns()
                        query("INSERT INTO client_messages "
                              "(id,device,device_seq,kind,target,body,received,state,state_at) "
                              "VALUES (?,'web',?,'say','session:s',?,1,'sent',1) ON CONFLICT DO NOTHING",
                              (key, i, b"hello"))
                        self.assertEqual(query(lookup, (key,))[-1], None)
                    record("stream.client_messages", stream)
                    record("receipt.total", before)
                    with write("event"):
                        query("SELECT * FROM sessions WHERE id='s'")
                        query("SELECT COUNT(*) FROM events WHERE session_id='s' AND kind='engine_prompt'")
                        stream = perf_counter_ns()
                        query("INSERT INTO events (session_id,kind,at,payload,write_id) "
                              "VALUES ('s','engine_prompt',1,'{}',?)", (key,))
                        query("UPDATE sessions SET first_prompt_text='hello' WHERE id='s' AND first_prompt_text=''")
                    record("stream.events", stream)
                    record("receipt_and_event.total", before)

        def proof():
            with connect() as (_, query, write):
                for i in range(n):
                    start.wait()
                    with write("proof"):
                        last = query("SELECT seq FROM proof_writes WHERE change_id='change' ORDER BY seq DESC LIMIT 1")
                        stream = perf_counter_ns()
                        allocate = "(SELECT coalesce(max(seq),0)+1 FROM proof_writes)" if sqlite else "DEFAULT"
                        seq, = query("INSERT INTO proof_writes "
                                     "(seq,change_id,write_id,digest,previous,delivery_snapshot) "
                                     f"VALUES ({allocate},'change',?,'digest',?,'{{}}') RETURNING seq",
                                     (str(i), last[0] if last else 0))
                        for j in range(6):
                            query("INSERT INTO proof_records (id,write_seq,version,kind,request_id,contract,"
                                  "contract_version,plan,requirement,record_pb) "
                                  "VALUES (?,?,1,'manifest','req','contract',1,1,'r',?)",
                                  (f"{i}.{j}", seq, bytes(4096)))
                    record("stream.proof_writes", stream)

        def fleet():
            with connect() as (_, query, write):
                for i in range(n):
                    start.wait()
                    with write("fleet"):
                        query("INSERT INTO fleet_capacity_entries (slot,revision,entry_id,entry_blob) "
                              "VALUES ('slot',?,?,?)", (i + 1, str(i), bytes(4096)))

        with ThreadPoolExecutor(max_workers=3) as pool:
            tasks = [pool.submit(fn) for fn in (interactive, proof, fleet)]
            for task in tasks:
                task.result()
        with connect() as (_, query, _):
            for table in ("events", "client_messages", "fleet_capacity_entries", "proof_writes"):
                self.assertEqual(query(f"SELECT COUNT(*) FROM {table}"), (n,))
        for label in sorted(samples):
            values = sorted(samples[label])
            print(engine, label, "ms n", len(values), "p50 p95 p99 max",
                  *[round(values[math.ceil(len(values) * p) - 1], 3) for p in (0.5, 0.95, 0.99, 1)])


if __name__ == "__main__":
    unittest.main()

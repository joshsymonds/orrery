"""Exercise independent admissions with a blocked writer and competing streams."""

from concurrent.futures import ThreadPoolExecutor
from threading import Barrier, Event
import unittest

import psycopg

from cluster import Cluster, HERE


class ConcurrencyTest(Cluster):
    @classmethod
    def setUpClass(cls):
        super().setUpClass()
        cls.sql((HERE / "baseline.sql").read_text())
        cls.sql((HERE / "changes.sql").read_text())

    def connection(self):
        conn = psycopg.connect(host=self.env["PGHOST"], user="fixture", dbname="postgres",
                               options="-c statement_timeout=10000", autocommit=True)
        self.addCleanup(conn.close)
        return conn

    def test_independent_receipt(self):
        proof, writer, receipt = self.connection(), self.connection(), self.connection()
        # Force the unaudited writer to wait behind the proof. An independent
        # receipt must commit even when an exclusive request is queued.
        waiting = Event()
        writer.execute("SET client_min_messages=log; SET log_lock_waits=on; SET deadlock_timeout='10ms'")
        writer.add_notice_handler(lambda notice: waiting.set() if notice.severity == "LOG" else None)

        def general_write():
            with writer.transaction():
                writer.execute("SELECT orrery_internal.begin_write()")
                writer.execute("SELECT orrery_internal.finish_write()")

        with ThreadPoolExecutor() as pool:
            with proof.transaction():
                proof.execute("SELECT orrery_internal.begin_write('proof')")
                proof.execute("""
                    INSERT INTO proof_writes (change_id,write_id,digest,previous,delivery_snapshot)
                    VALUES ('change','write','digest',0,'{}')""")
                proof.execute("""
                    INSERT INTO proof_records
                        (id,write_seq,version,kind,request_id,contract,contract_version,plan,requirement,record_pb)
                    VALUES ('record',1,1,'manifest','req','contract',1,1,'r','x')""")
                blocked = pool.submit(general_write)
                self.assertTrue(waiting.wait(timeout=5), "writer did not report a lock wait")
                self.assertEqual(proof.execute("SELECT pg_blocking_pids(%s)", (writer.info.backend_pid,))
                                 .fetchone(), ([proof.info.backend_pid],))
                with receipt.transaction():
                    receipt.execute("SET LOCAL lock_timeout = '250ms'")
                    receipt.execute("SELECT orrery_internal.begin_write('receipt')")
                    receipt.execute("""
                        INSERT INTO client_messages
                          (id,device,device_seq,kind,target,body,received,state,state_at)
                        VALUES ('msg','web',1,'say','session:test','',1,'sent',1)
                        ON CONFLICT DO NOTHING""")
                    receipt.execute("SELECT orrery_internal.finish_write()")
                with receipt.transaction():
                    receipt.execute("SET LOCAL lock_timeout = '250ms'")
                    receipt.execute("SELECT orrery_internal.begin_write('prompt')")
                    receipt.execute("""
                        INSERT INTO events (session_id,kind,at,payload,write_id)
                        VALUES ('test','engine_prompt',1,'{"promptId":"msg"}','msg')""")
                    delta = receipt.execute("SELECT orrery_internal.finish_write()").fetchone()[0]
                    self.assertEqual(delta, {"epics": [], "sessions": ["test"], "seq": 1})
                proof.execute("SELECT orrery_internal.finish_write()")
                self.assertEqual(proof.execute("SELECT count(*) FROM client_messages").fetchone(), (1,))
                self.assertEqual(proof.execute("SELECT pg_blocking_pids(%s)", (writer.info.backend_pid,))
                                 .fetchone(), ([proof.info.backend_pid],))
            blocked.result()

    def test_opposite_order(self):
        ready = Barrier(2, timeout=10)

        def append(conn, streams):
            with conn.transaction():
                conn.execute("SET LOCAL deadlock_timeout = '100ms'")
                ready.wait()
                conn.execute("SELECT orrery_internal.lock_streams(%s::text[])", (streams,))
                for stream in streams:
                    conn.execute("SELECT orrery_internal.next_cursor(%s)", (stream,))

        with ThreadPoolExecutor() as pool:
            streams = ["field_events", "prompt_states"]
            first = pool.submit(append, self.connection(), streams)
            second = pool.submit(append, self.connection(), streams[::-1])
            first.result()
            second.result()
        self.assertEqual(self.sql("""
            SELECT stream,high FROM orrery_internal.stream_heads
            WHERE stream IN ('field_events','prompt_states') ORDER BY stream"""),
            ["field_events|2", "prompt_states|2"])


if __name__ == "__main__":
    unittest.main()

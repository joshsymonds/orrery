"""Revision and wake parity for commit, rollback, trigger actions and skips."""

import unittest

import psycopg

from cluster import Cluster, HERE


class ChangesTest(Cluster):
    @classmethod
    def setUpClass(cls):
        super().setUpClass()
        cls.sql((HERE / "baseline.sql").read_text())
        cls.sql((HERE / "changes.sql").read_text())

    def setUp(self):
        self.pg = psycopg.connect(host=self.env["PGHOST"], user="fixture", dbname="postgres",
                                  autocommit=True)
        self.addCleanup(self.pg.close)

    def begin(self):
        self.pg.execute("SELECT orrery_internal.begin_write()")

    def flush(self):
        return self.pg.execute("SELECT orrery_internal.finish_write()").fetchone()[0]

    def test_outside_guard(self):
        with self.assertRaisesRegex(psycopg.Error, "outside"):
            self.pg.execute("INSERT INTO caller_events (event,session,at) VALUES ('z','s',1)")
        with self.assertRaisesRegex(psycopg.Error, "outside"):
            self.pg.execute("INSERT INTO sessions (id,server,pane) VALUES ('s','server','pane')")

    def test_reject_wrong_scope(self):
        # A statement targeting a table outside its lock must fail even if
        # it would touch no rows in this particular fixture.
        for scope, statement in (
            ("prompt", "DELETE FROM client_messages WHERE id='none'"),
            ("receipt", "UPDATE sessions SET pane='new'"),
            ("receipt", "DELETE FROM client_messages"),
            ("prompt", "TRUNCATE events"),
            ("prompt", "UPDATE steps SET status='done'"),
            ("receipt", "DELETE FROM steps"),
        ):
            with self.subTest(scope=scope, sql=statement), self.assertRaisesRegex(psycopg.Error, "scope"):
                with self.pg.transaction(force_rollback=True):
                    self.pg.execute("SELECT orrery_internal.begin_write(%s)", (scope,))
                    self.pg.execute(statement)

    def test_unfinished_write_cannot_commit(self):
        with self.assertRaisesRegex(psycopg.Error, "unfinished"):
            with self.pg.transaction():
                self.begin()
                self.pg.execute("INSERT INTO caller_events (event,session,at) VALUES ('unflushed','s',1)")
        self.assertEqual(self.pg.execute("SELECT count(*) FROM caller_events WHERE event='unflushed'").fetchone(), (0,))

    def test_reused_writer_storage(self):
        # Keep the same writer backend while another backend pins an old snapshot.
        # Each batch is larger than a heap page of single-boolean marker rows.
        sizes = []
        with psycopg.connect(host=self.env["PGHOST"], user="fixture", dbname="postgres") as reader:
            reader.execute("SET TRANSACTION ISOLATION LEVEL REPEATABLE READ")
            reader.execute("SELECT pg_current_snapshot()")
            for _ in range(3):
                for _ in range(512):
                    self.pg.execute("""
                        BEGIN;
                        SELECT orrery_internal.begin_write('receipt');
                        SELECT orrery_internal.finish_write();
                        COMMIT;
                    """)
                sizes.append(self.pg.execute("SELECT pg_relation_size('pg_temp.orrery_pending')").fetchone()[0])
        self.assertLessEqual(sizes[-1], sizes[0], sizes)

    def test_capture_and_rollback(self):
        with self.pg.transaction(force_rollback=True):
            self.begin()
            self.pg.execute("""
                INSERT INTO caller_events (event,session,at) VALUES ('a','session',1), ('b','second',1);
                UPDATE caller_events SET at=2 WHERE event='b';
                INSERT INTO events (session_id,kind,at,payload)
                VALUES ('other','test',1,'{}'),('session','test',2,'{}');
                DELETE FROM caller_events WHERE event='a'""")
            self.assertEqual(self.flush(), {"sessions": ["other", "second", "session"], "seq": 2})
        self.assertEqual(self.pg.execute("SELECT count(*) FROM events").fetchone(), (0,))
        with self.pg.transaction():
            self.begin()
            self.assertEqual(self.flush(), {"sessions": [], "seq": 0})

    def test_skipped_conflict_and_delete(self):
        for statement, sessions in (
            ("INSERT INTO caller_events (event,session,at) VALUES ('e','id',1)", ["id"]),
            ("INSERT INTO caller_events (event,session,at) VALUES ('e','id',1) ON CONFLICT DO NOTHING", []),
            ("DELETE FROM caller_events WHERE event='e'", ["id"]),
        ):
            with self.subTest(sql=statement), self.pg.transaction():
                self.begin()
                self.pg.execute(statement)
                self.assertEqual(self.flush(), {"sessions": sessions, "seq": 0})

    def test_step_changes_reach_the_caller(self):
        with self.pg.transaction(force_rollback=True):
            for statement, sessions in (
                ("""INSERT INTO steps (id,agent,prompt,output_schema,workspace,revision,worktree,done_value,
                        read_only,owned,started,checks,result,status,end_value,reason,ended,caller)
                    SELECT id,'','','','','','','',false,'',1,'[]','','','','',0,caller
                    FROM (VALUES ('called','caller'),('alone','')) AS made(id,caller)""", ["caller"]),
                ("UPDATE steps SET loop_stage='working' WHERE id='called'", ["caller"]),
                ("UPDATE steps SET loop_stage='working' WHERE id='alone'", []),
                ("UPDATE steps SET status='done' WHERE id='none'", []),
                # Only inserts and updates are captured.
                ("DELETE FROM steps WHERE id='called'", []),
            ):
                with self.subTest(sql=statement):
                    self.begin()
                    self.pg.execute(statement)
                    self.assertEqual(self.flush(), {"sessions": sessions, "seq": 0})

    def test_captured_tables(self):
        self.assertEqual(self.sql("""
            SELECT tgrelid::regclass::text FROM pg_trigger WHERE tgname='capture_session' ORDER BY 1"""),
            ["caller_events", "engine_text", "events", "prompt_states", "put_off_questions", "steps"])


if __name__ == "__main__":
    unittest.main()

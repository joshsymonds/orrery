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
            self.pg.execute("INSERT INTO epic_sessions (epic,session,call,at) VALUES ('z','s','c',1)")

    def test_capture_and_rollback(self):
        with self.pg.transaction(force_rollback=True):
            self.begin()
            self.pg.execute("""
                INSERT INTO epic_sessions (epic,session,call,at)
                VALUES ('b','session','call',1), ('a','session','call',1);
                UPDATE epic_sessions SET at=1;
                INSERT INTO events (session_id,kind,at,payload)
                VALUES ('other','test',1,'{}'),('session','test',2,'{}');
                DELETE FROM epic_sessions WHERE epic='a'""")
            delta = self.flush()
            self.assertEqual(delta, {"epics": ["a", "b"], "sessions": ["other", "session"], "seq": 2})
            self.assertEqual(self.pg.execute("SELECT revision FROM epic_revisions").fetchall(), [(1,), (1,)])
        self.assertEqual(self.pg.execute("SELECT count(*) FROM epic_revisions").fetchone(), (0,))
        with self.pg.transaction():
            self.begin()
            self.assertEqual(self.flush(), {"epics": [], "sessions": [], "seq": 0})

    def test_skipped_conflict_and_delete(self):
        with self.pg.transaction():
            self.begin()
            self.pg.execute("INSERT INTO epic_sessions (epic,session,call,at) VALUES ('e','id','call',1)")
            self.assertEqual(self.flush(), {"epics": ["e"], "sessions": ["id"], "seq": 0})
        with self.pg.transaction():
            self.begin()
            self.pg.execute("""
                INSERT INTO epic_sessions (epic,session,call,at)
                VALUES ('e','id','call',1) ON CONFLICT DO NOTHING""")
            self.assertEqual(self.flush(), {"epics": [], "sessions": [], "seq": 0})
        with self.pg.transaction():
            self.begin()
            self.pg.execute("DELETE FROM epic_sessions WHERE epic='e'")
            self.assertEqual(self.flush(), {"epics": ["e"], "sessions": [], "seq": 0})
        self.assertEqual(self.pg.execute("SELECT revision FROM epic_revisions WHERE epic='e'").fetchone(), (2,))

    def test_all_epic_columns(self):
        self.assertEqual(self.sql("""
            SELECT table_name FROM information_schema.columns c
            WHERE table_schema='public' AND column_name='epic' AND table_name NOT IN
                ('epic_revisions','pending_notices','pushed_epic_notices','steps','epic_host_calls','failure_occurrences')
            AND EXISTS (SELECT 1 FROM pg_tables WHERE schemaname='public' AND tablename=c.table_name)
            AND NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgname='capture_epic'
                AND tgrelid=to_regclass('public.' || c.table_name))"""), [])


if __name__ == "__main__":
    unittest.main()

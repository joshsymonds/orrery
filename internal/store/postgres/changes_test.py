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
        with self.assertRaisesRegex(psycopg.Error, "outside"):
            self.pg.execute("INSERT INTO sessions (id,server,pane) VALUES ('s','server','pane')")

    def test_reject_wrong_scope(self):
        # A statement targeting a table outside its lock must fail even if
        # it would touch no rows in this particular fixture.
        for scope, statement in (
            ("proof", "DELETE FROM client_messages"),
            ("prompt", "DELETE FROM proof_records"),
            ("receipt", "UPDATE sessions SET pane='new'"),
            ("receipt", "DELETE FROM client_messages"),
            ("prompt", "TRUNCATE events"),
            ("proof", "UPDATE contracts SET id=id"),
        ):
            with self.subTest(scope=scope, sql=statement), self.assertRaisesRegex(psycopg.Error, "scope"):
                with self.pg.transaction(force_rollback=True):
                    self.pg.execute("SELECT orrery_internal.begin_write(%s)", (scope,))
                    self.pg.execute(statement)

    def test_unfinished_write_cannot_commit(self):
        with self.assertRaisesRegex(psycopg.Error, "unfinished"):
            with self.pg.transaction():
                self.begin()
                self.pg.execute("INSERT INTO epic_sessions (epic,session,call,at) VALUES ('unflushed','s','c',1)")
        self.assertEqual(self.pg.execute("SELECT count(*) FROM epic_sessions WHERE epic='unflushed'").fetchone(), (0,))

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

    def test_indirect_changes(self):
        with self.pg.transaction(force_rollback=True):
            self.begin()
            self.pg.execute("""
                INSERT INTO sessions (id,server,pane) VALUES ('steerer','host','pane');
                INSERT INTO epics (id,repository,title,approved,intent,care,approach,release_then,
                                   checks,phase,created,changed,steerer)
                VALUES ('work','repo','','','','','','','','',1,1,'steerer');
                INSERT INTO evidence_runs (id,epic,item,revision,phase,source,state,spec,created)
                VALUES ('run','work','task','rev','red','captured','waiting','',1);
                INSERT INTO epic_triggers (epic,id,cause,state,created)
                VALUES ('work','episode','test','pending',1);
                INSERT INTO build_blockages (change_id,task,position,episode,problem,since,observed)
                VALUES ('work',1,'pos','episode','problem',1,1);
                INSERT INTO design_conversations VALUES ('design',1,'first','',1),('design',2,'latest','first',2);
                INSERT INTO design_steps (step,design,kind,subject,repository,revision,delta,created)
                VALUES ('step','design','research','','repo','rev','',1)""")
            moved = {"epics": ["work"], "sessions": ["steerer"], "seq": 0}
            self.assertEqual(self.flush(), moved)
            self.begin()
            self.pg.execute("INSERT INTO evidence_artifacts (run,position,path,state) VALUES ('run',1,'a','kept')")
            self.assertEqual(self.flush(), moved)
            self.begin()
            self.pg.execute("UPDATE evidence_artifacts SET path=path WHERE run='run'")
            self.assertEqual(self.flush(), moved)
            self.begin()
            self.pg.execute("DELETE FROM build_blockages WHERE change_id='work'")
            self.assertEqual(self.flush(), moved)
            state = self.pg.execute("SELECT state FROM epic_triggers WHERE id='episode'").fetchone()
            self.assertEqual(state, ("consumed",))
            self.begin()
            self.pg.execute("UPDATE design_steps SET doing='reviewing' WHERE step='step'")
            self.assertEqual(self.flush(), {"epics": [], "sessions": ["latest"], "seq": 0})
            self.begin()
            self.pg.execute("DELETE FROM design_steps WHERE step='step'")
            self.assertEqual(self.flush(), {"epics": [], "sessions": [], "seq": 0})


if __name__ == "__main__":
    unittest.main()

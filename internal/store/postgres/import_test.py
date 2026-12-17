"""Rehearse an offline copy to a disposable cluster, including failure paths."""

from pathlib import Path
import sqlite3
import tempfile
import unittest

import psycopg

from cluster import Cluster, HERE
from migrate import import_snapshot, verify, verify_contents, Refused
from preflight import inspect_source


class ImportTest(Cluster):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.path = Path(tmp.name) / "snapshot.db"
        db = sqlite3.connect(self.path)
        self.addCleanup(db.close)
        db.executescript("BEGIN;\n" + (HERE.parent / "schema.sql").read_text() + "\nCOMMIT;")
        db.executescript("""
            INSERT INTO client_messages
                (rowid,id,device,device_seq,kind,target,body,received,state,state_at)
            VALUES (701,'msg','web',1,'say','session:test',x'00ff09',1,'sent',1);
            INSERT INTO events (seq,session_id,kind,at,payload)
            VALUES (9007199254740993,'s','test',1,'{}');
            DELETE FROM events;
            INSERT INTO account_default VALUES (1, 'account');
            INSERT INTO process_run_tests VALUES (123,'name','pkg',1,'pass');
            INSERT INTO process_run_tests VALUES (123,'name','pkg',1,'pass');
            INSERT INTO sessions (id, server, pane, question, background)
            VALUES ('id', 'server', 'pane', 'café' || char(10) || '中', 1);
            INSERT INTO epic_node_checks
                (rowid,id,epic,path,revision,argv,limit_seconds,needs,state,created,sample_key)
            VALUES (501,'z','e','check','revision','[]',60,'[]','ended',1,'shared'),
                   (503,'a','e','check','revision','[]',60,'[]','ended',1,'shared');
        """)
        self.db = db
        self.sql("CREATE DATABASE rehearsal")
        self.addCleanup(self.sql, "DROP DATABASE rehearsal")
        self.pg = psycopg.connect(host=self.env["PGHOST"], user="fixture",
                                  dbname="rehearsal", autocommit=True)
        self.addCleanup(self.pg.close)

    def test_display_text_repair_preserves_events_and_reports_counts(self):
        self.db.executescript("""
            UPDATE sessions SET first_prompt_text = 'before' || char(0) || 'after',
                latest_reply = CAST(x'618062' AS TEXT), turn_output = x'610062';
            INSERT INTO events(session_id,kind,at,payload) VALUES ('id','prompt',1,'{"text":"before\\u0000after"}');
        """)
        report = import_snapshot(self.path, self.pg, clear_proofs_and_inbox=True)
        self.assertEqual(report, verify(self.pg))
        self.assertEqual(report["tables"]["sessions"]["display_repairs"],
                         {"first_prompt_text": 1, "turn_output": 1, "latest_reply": 1})
        self.assertEqual(self.pg.execute(
            "SELECT first_prompt_text,latest_reply,turn_output FROM sessions").fetchone(),
            ("before\ufffdafter", "a\ufffdb", "a\ufffdb"))
        self.assertEqual(self.pg.execute("SELECT payload FROM events").fetchone(),
                         (r'{"text":"before\u0000after"}',))

    def test_clear_proof_history_and_inbox_keeps_transcripts_and_high_water(self):
        with sqlite3.connect(self.path) as db:
            db.executescript("""
                INSERT INTO events(session_id,kind,at,payload) VALUES ('id','prompt',1,'{"text":"kept"}');
                INSERT INTO host_inbox(id,host,kind,queued,work,settled)
                    VALUES (17,'node',38,1,x'01',NULL),(18,'node',40,1,x'02',2);
                INSERT INTO proof_writes VALUES(1,'change','proof','hash',0,'{}');
                INSERT INTO proof_records VALUES('record',1,1,'manifest','','',0,0,'',x'01');
                INSERT INTO proof_runs(work_id,generation,isolation,reservation,source_id,manifest_id,state)
                    VALUES ('work',1,'repo','{}','record','record','reserved');
                INSERT INTO proof_placements VALUES('work',1,'capture',x'01');
            """)
        db.close()
        report = import_snapshot(self.path, self.pg, clear_proofs_and_inbox=True)
        self.assertEqual(report, verify(self.pg))
        self.assertEqual(report["discarded"]["host_inbox"], 2)
        self.assertEqual(report["discarded"]["proof_records"], 1)
        for table in report["discarded"]:
            self.assertEqual(report["tables"][table]["count"], 0)
        self.assertEqual(self.pg.execute("SELECT payload FROM events").fetchone(), ('{"text":"kept"}',))
        self.assertEqual(self.pg.execute("SELECT id FROM sessions").fetchone(), ("id",))
        with self.pg.transaction(force_rollback=True):
            self.pg.execute("SELECT orrery_internal.begin_write()")
            self.assertEqual(self.pg.execute("""
                INSERT INTO host_inbox(host,kind,queued,work) VALUES ('node',38,3,'') RETURNING id
            """).fetchone(), (19,))
            self.assertEqual(self.pg.execute("""
                INSERT INTO proof_writes(change_id,write_id,digest,previous,delivery_snapshot)
                VALUES ('change','next','hash',0,'{}') RETURNING seq
            """).fetchone(), (2,))
        with sqlite3.connect(self.path) as db:
            self.assertEqual(db.execute("SELECT count(*) FROM host_inbox").fetchone(), (2,))
            self.assertEqual(db.execute("SELECT count(*) FROM proof_records").fetchone(), (1,))
        db.close()

    def test_copy_and_seal(self):
        report = import_snapshot(self.path, self.pg)
        self.assertEqual(report, verify(self.pg))
        self.assertEqual(len(report["tables"]), 213)
        self.assertEqual(report["orphans"], {"process_run_tests": 2})
        self.assertEqual(self.pg.execute("SELECT revision FROM usage_account_revision").fetchone(), (2,))
        self.assertEqual(self.pg.execute("SELECT body,source_ordinal FROM client_messages").fetchone(),
                         (bytes.fromhex("00ff09"), 701))
        self.assertEqual(self.pg.execute("SELECT question,background FROM sessions").fetchone(),
                         ("café\n中", True))
        self.assertEqual(self.pg.execute("""
            SELECT id,source_ordinal FROM epic_node_checks WHERE sample_key='shared'
            ORDER BY state='running' DESC,created DESC,source_ordinal DESC LIMIT 1
        """).fetchone(), ("a", 503))
        with self.pg.transaction(force_rollback=True):
            self.assertEqual(self.pg.execute(
                "SELECT orrery_internal.next_cursor('epic_node_checks')").fetchone(), (504,))
        with self.assertRaises(Refused):
            import_snapshot(self.path, self.pg)
        with self.pg.transaction(force_rollback=True):
            self.pg.execute("SELECT orrery_internal.begin_write()")
            row = self.pg.execute("""
                INSERT INTO events (session_id,kind,at,payload) VALUES ('s','test',2,'{}') RETURNING seq
            """).fetchone()
            self.assertEqual(row, (9007199254740994,))
        with self.pg.transaction():
            self.pg.execute("SELECT orrery_internal.begin_write()")
            self.pg.execute("UPDATE client_messages SET body=decode('0000','hex')")
            self.pg.execute("SELECT orrery_internal.finish_write()")
        with self.assertRaisesRegex(Refused, "client_messages"):
            verify(self.pg)

    def test_restore_offline_import(self):
        report = import_snapshot(self.path, self.pg)
        archive = self.path.with_suffix(".dump")
        self.run_pg("pg_dump", "-Fc", "-f", str(archive), "rehearsal")
        self.sql("CREATE DATABASE restored")
        self.addCleanup(self.sql, "DROP DATABASE restored")
        self.run_pg("pg_restore", "--single-transaction", "-d", "restored", str(archive))
        with psycopg.connect(host=self.env["PGHOST"], user="fixture",
                             dbname="restored", autocommit=True) as restored:
            self.assertEqual(verify(restored), report)
            with restored.transaction():
                restored.execute("SELECT orrery_internal.begin_write('prompt')")
                restored.execute("""
                    INSERT INTO events (session_id,kind,at,payload) VALUES ('s','test',2,'{}')
                """)
                delta = restored.execute("SELECT orrery_internal.finish_write()").fetchone()[0]
            self.assertEqual(delta, {"seq": 9007199254740994, "sessions": ["s"], "epics": []})

    def test_verify_detects_target_drift(self):
        report = import_snapshot(self.path, self.pg)
        for ddl in (
            "ALTER TABLE events ENABLE ROW LEVEL SECURITY",
            "ALTER TABLE events SET UNLOGGED",
            "CREATE RULE discard AS ON INSERT TO events DO INSTEAD NOTHING",
            "UPDATE orrery_internal.controller_schema SET version=version+1",
            "ALTER TABLE client_messages DISABLE TRIGGER guard_store_write",
            "DROP TRIGGER capture_session ON events",
            "DROP INDEX host_inbox_follow",
            "ALTER TABLE events ALTER COLUMN seq DROP DEFAULT",
            "ALTER TABLE events DROP CONSTRAINT events_pkey",
            "ALTER FUNCTION orrery_internal.finish_write() RENAME TO missing",
        ):
            with self.subTest(ddl=ddl), self.pg.transaction(force_rollback=True):
                self.pg.execute(ddl)
                with self.assertRaisesRegex(Refused, "target schema"):
                    verify_contents(self.pg, self.source, report)
        self.assertEqual(report, verify(self.pg))

    def test_atomic_failure(self):
        self.db.executescript("UPDATE sessions SET question = char(0)")
        with self.assertRaisesRegex(Refused, "sessions.question"):
            import_snapshot(self.path, self.pg)
        self.assertEqual(self.sql_count(), 0)

    def test_refuse_partial_target(self):
        self.pg.execute("CREATE TABLE existing(id bigint)")
        with self.assertRaises(Refused):
            import_snapshot(self.path, self.pg)
        self.assertEqual(self.sql_count(), 1)

    def test_refuse_wal(self):
        self.db.executescript("PRAGMA journal_mode=WAL; DELETE FROM sessions;")
        with self.assertRaisesRegex(Refused, "WAL"):
            import_snapshot(self.path, self.pg)
        self.assertEqual(self.sql_count(), 0)

    def test_closed_wal_snapshot(self):
        self.db.executescript("PRAGMA journal_mode=WAL; UPDATE sessions SET pane='closed';")
        self.db.close()
        inspect_source(self.path)
        for suffix in ("-wal", "-shm"):
            self.assertFalse(Path(str(self.path) + suffix).exists())
        self.assertEqual(import_snapshot(self.path, self.pg), verify(self.pg))

    def sql_count(self):
        return self.pg.execute("SELECT count(*) FROM pg_tables WHERE schemaname='public'").fetchone()[0]


if __name__ == "__main__":
    unittest.main()

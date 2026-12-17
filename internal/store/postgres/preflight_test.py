"""Exercise a disposable SQLite source, with no controller or running PostgreSQL."""

from pathlib import Path
import sqlite3
import tempfile
import unittest

from preflight import inspect_source, IncompatibleSource

HERE = Path(__file__).resolve().parent


class PreflightTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.db = Path(tmp.name) / "test ?#.db"
        self.source = sqlite3.connect(self.db)
        self.addCleanup(self.source.close)
        self.source.executescript("BEGIN;\n" + (HERE.parent / "schema.sql").read_text() + "\nCOMMIT;")
        self.source.execute("PRAGMA journal_mode=WAL")

    def change(self, statement):
        self.source.executescript(statement)
        self.source.commit()

    def test_counts_json_nuls_without_counting_literal_escapes(self):
        self.change(r"""
            INSERT INTO events(session_id,kind,at,payload) VALUES
              ('s','engine_block',1,'{"content":"a\u0000b"}'),
              ('s','engine_block',2,'{"content":"a\\u0000b"}'),
              ('s','engine_block',3,'{"content":"a\\\u0000b"}');
            INSERT INTO delivery_plans(contract,revision,version,body)
              VALUES ('c',1,1,'{"detail":"a\u0000b"}');
            INSERT INTO steps(id,agent,prompt,output_schema,workspace,revision,worktree,done_value,
              read_only,owned,gate,gate_limit,started,checks,result,status,end_value,reason,ended)
            VALUES ('s','','','','','','','',0,'','',0,1,'','{"detail":"a\u0000b"}','','','',2);
        """)
        report = inspect_source(self.db)
        self.assertEqual(report["tables"]["events"]["escaped_nuls"], 2)
        self.assertEqual(report["tables"]["steps"]["escaped_nuls"], 1)
        self.assertEqual(report["tables"]["delivery_plans"]["escaped_nuls"], 1)

    def test_wal_snapshot_and_deleted_cursor(self):
        self.change("""
            INSERT INTO events (seq,session_id,kind,at,payload)
            VALUES (9007199254740993,'session','test',1,'{}');
            DELETE FROM events;
            INSERT INTO client_messages (id,device,device_seq,kind,target,body,received,state,state_at)
            VALUES ('msg','web',1,'say','session:test',x'00ff',1,'sent',1);
        """)
        self.assertTrue(Path(str(self.db) + "-wal").is_file())
        version = self.source.execute("PRAGMA data_version").fetchone()
        report = inspect_source(self.db)
        self.assertEqual(report["version"], 256)
        self.assertEqual(len(report["tables"]), 213)
        self.assertEqual(report["tables"]["client_messages"]["count"], 1)
        self.assertEqual(report["tables"]["events"]["count"], 0)
        self.assertEqual(report["tables"]["events"]["high"], 9007199254740993)
        self.assertEqual(self.source.execute("PRAGMA data_version").fetchone(), version)

    def test_missing_source_is_not_created(self):
        path = self.db.with_name("missing.db")
        with self.assertRaises(IncompatibleSource):
            inspect_source(path)
        self.assertFalse(path.exists())

    def test_litestream_bookkeeping_is_source_only(self):
        self.change("""
            CREATE TABLE _litestream_seq (id INTEGER PRIMARY KEY, seq INTEGER);
            CREATE TABLE _litestream_lock (id INTEGER);
            INSERT INTO _litestream_seq VALUES (1, 912);
        """)
        report = inspect_source(self.db)
        self.assertNotIn("_litestream_lock", report["tables"])
        self.assertNotIn("_litestream_seq", report["tables"])
        self.change("ALTER TABLE _litestream_lock ADD COLUMN unexpected TEXT;")
        with self.assertRaisesRegex(IncompatibleSource, "_litestream_lock"):
            inspect_source(self.db)

    def test_schema_drift(self):
        self.change("DROP TRIGGER proof_records_update;")
        with self.assertRaisesRegex(IncompatibleSource, "proof_records_update"):
            inspect_source(self.db)

    def test_missing_migration_below_head(self):
        self.change("DELETE FROM goose_db_version WHERE version_id=221;")
        with self.assertRaisesRegex(IncompatibleSource, "migration"):
            inspect_source(self.db)

    def test_future_migration(self):
        self.change("INSERT INTO goose_db_version(version_id,is_applied) VALUES (257,1);")
        with self.assertRaisesRegex(IncompatibleSource, "migration"):
            inspect_source(self.db)

    def test_rejects_invalid_values_without_printing_contents(self):
        for column, value in [
            ("id", "NULL"),
            ("question", "'private prompt' || char(0)"),
            ("question", "CAST(x'80' AS TEXT)"),
            ("question", "x'00'"),
            ("started", "'private prompt'"),
            ("background", "3"),
        ]:
            with self.subTest(column=column, value=value):
                self.change(f"""
                    DELETE FROM sessions;
                    INSERT INTO sessions (id, server, pane) VALUES ('s', 'server', 'pane');
                    UPDATE sessions SET {column} = {value};
                """)
                with self.assertRaisesRegex(IncompatibleSource, f"sessions[.]{column}") as caught:
                    inspect_source(self.db)
                self.assertNotIn("private prompt", str(caught.exception))

    def test_broken_reference(self):
        self.change("""
            PRAGMA foreign_keys=OFF;
            INSERT INTO proof_links VALUES ('a','b','c','cite');
        """)
        report = inspect_source(self.db)
        self.assertEqual(report["orphans"], {"proof_links": 3})


if __name__ == "__main__":
    unittest.main()

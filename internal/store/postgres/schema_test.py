"""Check the PostgreSQL baseline against the frozen SQLite import contract."""

import os
from pathlib import Path
import sqlite3
import subprocess
import tempfile
import unittest

HERE = Path(__file__).resolve().parent


class BaselineTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.source = sqlite3.connect(":memory:")
        cls.addClassCleanup(cls.source.close)
        cls.source.executescript((HERE.parent / "schema.sql").read_text())
        # initdb, pg_ctl and psql must never inherit a service or connection
        # string. Use a private socket, no TCP, and a short socket path.
        private = tempfile.TemporaryDirectory(prefix="orrery-pg-")
        cls.addClassCleanup(private.cleanup)
        root = Path(private.name)
        cls.env = {key: value for key, value in os.environ.items() if not key.startswith("PG")}
        cls.env.update(PGDATA=str(root / "data"), PGHOST=str(root), PGUSER="fixture",
                       PGDATABASE="postgres", LC_ALL="C")
        cls.run_pg("initdb", "-U", "fixture", "-A", "trust", "-E", "UTF8", "--no-locale")
        with (root / "data/postgresql.conf").open("a") as config:
            config.write("\nlisten_addresses = ''\n")
            config.write("unix_socket_directories = '%s'\n" % str(root).replace("'", "''"))
        cls.run_pg("pg_ctl", "-w", "-l", str(root / "log"), "start")
        cls.addClassCleanup(cls.run_pg, "pg_ctl", "-w", "-m", "fast", "stop")
        cls.sql((HERE / "baseline.sql").read_text())

    @classmethod
    def run_pg(cls, *args, sql=None):
        return subprocess.run(args, env=cls.env, check=True, text=True, input=sql,
                              stdout=subprocess.PIPE).stdout

    @classmethod
    def sql(cls, statement):
        return cls.run_pg("psql", "-XAtq", "-v", "ON_ERROR_STOP=1", sql=statement).splitlines()

    def test_columns(self):
        types = {"INTEGER": "bigint", "TEXT": "text", "REAL": "double precision",
                 "BLOB": "bytea", "BOOLEAN": "boolean"}
        expected = []
        for table, name, kind, required, pk in self.source.execute("""
            SELECT m.name, c.name, c.type, c."notnull", c.pk
            FROM sqlite_schema m, pragma_table_info(m.name) c
            WHERE m.type='table' AND m.name NOT LIKE 'sqlite_%' AND m.name <> 'goose_db_version'
            ORDER BY m.name, c.cid"""):
            nullable = "NO" if required or pk else "YES"
            expected.append(f"{table}|{name}|{types[kind.upper()]}|{nullable}")
        actual = self.sql("""
            SELECT table_name, column_name, data_type, is_nullable
            FROM information_schema.columns JOIN information_schema.tables
            USING (table_catalog, table_schema, table_name)
            WHERE table_schema = 'public' AND table_type = 'BASE TABLE'
            ORDER BY table_name COLLATE "C", ordinal_position""")
        self.assertEqual(expected, actual)

    def test_objects(self):
        expected = {f"{kind}|{name}" for kind, name in self.source.execute("""
            SELECT type, name FROM sqlite_schema
            WHERE type IN ('trigger', 'index', 'view') AND sql IS NOT NULL""")}
        actual = self.sql("""
            SELECT 'trigger', tgname FROM pg_trigger WHERE NOT tgisinternal
            UNION SELECT 'view', viewname FROM pg_views WHERE schemaname = 'public'
            UNION SELECT 'index', indexname FROM pg_indexes WHERE schemaname = 'public'""")
        self.assertFalse(expected.difference(actual), expected.difference(actual))

    def test_rollback_and_binary_receipt(self):
        result = self.sql("""
            BEGIN;
            INSERT INTO client_messages (id,device,device_seq,kind,target,body,received,state,state_at)
            VALUES ('msg','web',1,'say','session:test',decode('00ff','hex'),1,'sent',1);
            SELECT encode(body,'hex') FROM client_messages;
            ROLLBACK;
            SELECT count(*) FROM client_messages;""")
        self.assertEqual(result, ["00ff", "0"])

    def test_revision_trigger(self):
        result = self.sql("""
            BEGIN;
            INSERT INTO account_default VALUES (1, 'one');
            UPDATE account_default SET account='one';
            UPDATE account_default SET account='two';
            DELETE FROM account_default;
            SELECT revision FROM usage_account_revision;
            ROLLBACK;
            SELECT revision FROM usage_account_revision;""")
        self.assertEqual(result, ["4", "1"])

    def test_fleet_head_and_immutability(self):
        self.sql("""
            BEGIN;
            INSERT INTO fleet_capacity_entries (slot,revision,entry_id,entry_blob)
            VALUES ('slot',1,'initial',decode('01','hex'));
            DO $$
            BEGIN
                BEGIN
                    INSERT INTO fleet_capacity_entries (slot,revision,entry_id,entry_blob)
                    VALUES ('slot',3,'skip',decode('02','hex'));
                    RAISE EXCEPTION 'skipped a revision';
                EXCEPTION WHEN OTHERS THEN
                    IF SQLERRM <> 'stale fleet capacity head' THEN RAISE; END IF;
                END;
                BEGIN
                    DELETE FROM fleet_capacity_entries WHERE entry_id = 'initial';
                    RAISE EXCEPTION 'deleted a committed entry';
                EXCEPTION WHEN OTHERS THEN
                    IF SQLERRM <> 'immutable fleet capacity entry' THEN RAISE; END IF;
                END;
            END $$;
            ROLLBACK;""")

    def test_cursor_order(self):
        for table, statement in [
            ("events", "INSERT INTO events(session_id,kind,at,payload) VALUES('s','test',1,'{}') RETURNING seq"),
            ("device_inbox", "INSERT INTO device_inbox(device,kind,item,queued) VALUES('d','test','a',1) RETURNING id"),
            ("host_inbox", "INSERT INTO host_inbox(host,kind,work,queued) VALUES('h',1,'',1) RETURNING id"),
        ]:
            with self.subTest(table=table), subprocess.Popen(
                ["psql", "-XAtq", "-v", "ON_ERROR_STOP=1"], env=self.env, text=True,
                stdin=subprocess.PIPE, stdout=subprocess.PIPE
            ) as holder:
                try:
                    holder.stdin.write("BEGIN; " + statement + ";\n")
                    holder.stdin.flush()
                    first = int(holder.stdout.readline())
                    # The held cursor must not serialize unrelated streams.
                    self.sql("""
                        BEGIN;
                        SET LOCAL lock_timeout = '1ms';
                        INSERT INTO client_messages (id,device,device_seq,kind,target,body,received,state,state_at)
                        VALUES ('unrelated','other',1,'say','session:test','',1,'sent',1);
                        ROLLBACK;""")
                    # Fail fast on a conflicting lock. A sequence alone would
                    # let this insert commit before the lower cursor.
                    self.sql(f"""
                        SET lock_timeout = '1ms';
                        DO $$
                        BEGIN
                            {statement.split(" RETURNING")[0]};
                            RAISE EXCEPTION 'later cursor committed out of order';
                        EXCEPTION WHEN lock_not_available THEN NULL;
                        END $$;""")
                finally:
                    holder.communicate("COMMIT;\n")
                self.assertEqual(holder.returncode, 0)
                self.assertGreater(int(self.sql(statement)[0]), first)


if __name__ == "__main__":
    unittest.main()

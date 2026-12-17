"""Check the PostgreSQL baseline against the frozen SQLite import contract."""

import subprocess
import unittest

from cluster import Cluster, HERE


class BaselineTest(Cluster):
    @classmethod
    def setUpClass(cls):
        super().setUpClass()
        cls.sql((HERE / "baseline.sql").read_text())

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
            WHERE table_schema = 'public' AND table_type = 'BASE TABLE' AND column_name <> 'source_ordinal'
            ORDER BY table_name COLLATE "C", ordinal_position""")
        self.assertEqual(expected, actual)

    def test_ordinal_columns_and_pruning(self):
        self.assertEqual(self.sql("""
            SELECT table_name FROM information_schema.columns
            WHERE table_schema='public' AND column_name='source_ordinal' AND data_type='bigint'
            AND is_nullable='NO' ORDER BY table_name COLLATE "C" """),
            ["client_messages", "cron_jobs", "delivery_changes", "epic_node_checks", "epic_node_runs",
             "evidence_runs", "signal_attempts"])
        self.assertEqual(self.sql("SELECT count(*) FROM pg_constraint WHERE contype='f'"), ["0"])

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

    def test_live_reservation_with_build_manifest(self):
        self.assertEqual(self.sql("""
            BEGIN;
            WITH inputs AS (
                SELECT string_agg(md5(n::text),'') AS manifest FROM generate_series(1,65536) AS n
            )
            INSERT INTO proof_runs (work_id,generation,isolation,reservation,source_id,manifest_id,state)
            SELECT 'build',1,'repo',json_build_object('actual',manifest)::text,'src','id','reserved' FROM inputs;
            SELECT length(reservation) > 2000000 FROM proof_runs WHERE work_id='build';
            ROLLBACK;"""), ["t"])

    def test_wide_command(self):
        self.assertEqual(self.sql("""
            BEGIN;
            WITH input AS (
                SELECT string_agg(md5(n::text),'') AS script FROM generate_series(1,1024) AS n
            )
            INSERT INTO process_runs (kind,repository,argv,command_key)
            SELECT 'command','repo',json_build_array('bash','-c',script)::text,script FROM input;
            SELECT length(command_key) FROM process_runs WHERE repository='repo';
            ROLLBACK;"""), ["32768"])

    def test_inbox_indexes(self):
        # The SQLite statements force an index. Check PostgreSQL's choice
        # with selective host and kind predicates over a wide range. A
        # narrow contiguous range can be cheaper via the primary key.
        plan = "\n".join(self.sql("""
            BEGIN;
            INSERT INTO host_inbox (id,host,kind,work,queued,follow)
            SELECT 1000000 + n,'h' || n % 100, n % 13, '',n,'f' || n FROM generate_series(1,30000) AS n;
            ANALYZE host_inbox;
            EXPLAIN SELECT * FROM host_inbox
                WHERE host='h1' AND kind=1 AND id BETWEEN 1000001 AND 1030000 ORDER BY id;
            EXPLAIN SELECT * FROM host_inbox
                WHERE host='h1' AND follow IN ('f10001','f10101') ORDER BY id;
            ROLLBACK;"""))
        self.assertIn("host_inbox_host_kind_id", plan)
        self.assertIn("host_inbox_follow", plan)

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

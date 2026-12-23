"""Check the PostgreSQL baseline's columns, indexes, triggers and cursors."""

import subprocess
import unittest

from cluster import Cluster, HERE


class BaselineTest(Cluster):
    @classmethod
    def setUpClass(cls):
        super().setUpClass()
        cls.sql((HERE / "baseline.sql").read_text())

    def test_ordinal_columns_and_pruning(self):
        self.assertEqual(self.sql("""
            SELECT table_name FROM information_schema.columns
            WHERE table_schema='public' AND column_name='source_ordinal' AND data_type='bigint'
            AND is_nullable='NO' ORDER BY table_name COLLATE "C" """),
            ["client_messages", "cron_jobs"])
        self.assertEqual(self.sql("SELECT count(*) FROM pg_constraint WHERE contype='f'"), ["0"])

    def test_rollback_and_binary_receipt(self):
        result = self.sql("""
            BEGIN;
            INSERT INTO client_messages (id,device,device_seq,kind,target,body,received,state,state_at)
            VALUES ('msg','web',1,'say','session:test',decode('00ff','hex'),1,'sent',1);
            SELECT encode(body,'hex') FROM client_messages;
            ROLLBACK;
            SELECT count(*) FROM client_messages;""")
        self.assertEqual(result, ["00ff", "0"])

    def test_scratch_step_is_read_only(self):
        insert = """
            INSERT INTO steps (id,agent,prompt,output_schema,workspace,revision,worktree,done_value,
                read_only,scratch,owned,started,checks,result,status,end_value,reason,ended)
            VALUES ('s','','','','','','','',{},{},'',1,'[]','','','','',0)"""
        self.assertEqual(self.sql(f"""
            BEGIN;
            {insert.format("true", "true")};
            SELECT read_only,scratch FROM steps;
            ROLLBACK;
            DO $$
            BEGIN
                {insert.format("false", "true")};
                RAISE EXCEPTION 'stored a writable scratch step';
            EXCEPTION WHEN check_violation THEN NULL;
            END $$;
            SELECT count(*) FROM steps;"""), ["t|t", "0"])

    def test_inbox_indexes(self):
        # Check PostgreSQL's choice with selective host and kind predicates
        # over a wide range. A narrow contiguous range can be cheaper via
        # the primary key.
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

"""Validate the native query set with sqlc and the server before changing callers."""

import re
import subprocess
import unittest

import psycopg

from cluster import Cluster, HERE


def statements(directory):
    queries = {}
    for file in directory.glob("*.sql.go"):
        for name, sql in re.findall(r"`-- name: (\w+) :\w+\n([^`]+)`", file.read_text()):
            if name in queries:
                raise ValueError(f"duplicate query {name}")
            queries[name] = sql
    return queries


class QueriesTest(Cluster):
    @classmethod
    def setUpClass(cls):
        super().setUpClass()
        cls.sql((HERE / "baseline.sql").read_text())
        cls.sql((HERE / "changes.sql").read_text())
        subprocess.run(["sqlc", "diff"], cwd=HERE.parents[2], check=True)
        cls.queries = statements(HERE.parent / "sqlcgen")

    def connect(self):
        pg = psycopg.connect(host=self.env["PGHOST"], user="fixture", dbname="postgres",
                             cursor_factory=psycopg.RawCursor, autocommit=True)
        self.addCleanup(pg.close)
        return pg

    def test_inventory_and_parameter_types(self):
        expected = {name for file in [HERE.parent / "queries.sql", *(HERE.parent / "queries").glob("*.sql")]
                    for name in re.findall(r"-- name: (\w+) :", file.read_text())}
        self.assertTrue(expected)
        self.assertEqual(self.queries.keys(), expected)
        pg = self.connect()
        for name, query in self.queries.items():
            with self.subTest(name=name):
                pg.execute("PREPARE check_query AS " + query)
                pg.execute("DEALLOCATE check_query")

    def test_unknown_completion_is_not_latest(self):
        pg = self.connect()
        with pg.transaction(force_rollback=True):
            pg.execute("SELECT orrery_internal.begin_write()")
            pg.execute("""
                INSERT INTO process_runs (kind,repository,machine,ended)
                VALUES ('command','project','a',1000),('command','project','b',NULL),
                       ('command','project','c',2000)""")
            row = pg.execute(self.queries["LatestCommandMachine"], ("project", "[]")).fetchone()
            self.assertEqual(row[0], "c")

    def test_nul_in_tool_output(self):
        pg = self.connect()
        payload = r'{"kind":"tool_call","content":"a\u0000b","toolUseId":"literal\\u0000"}'
        with pg.transaction(force_rollback=True):
            pg.execute("SELECT orrery_internal.begin_write()")
            pg.execute(self.queries["InsertEvent"], ("tool", "engine_block", 1, payload))
            self.assertEqual(pg.execute(self.queries["HasStepWork"], ("tool",)).fetchone(), (1,))
            calls = pg.execute(self.queries["ListTurnCallBlocks"], ("tool",)).fetchall()
            self.assertEqual(calls, [(r"literal\u0000", 1)])
            self.assertEqual(pg.execute("SELECT payload FROM events WHERE session_id='tool'").fetchone(), (payload,))
            projected = pg.execute("SELECT orrery_internal.project_json($1)->>'content'", (payload,)).fetchone()
            self.assertEqual(projected, ("a\ufffdb",))

    def test_step_summary_with_binary_output(self):
        pg = self.connect()
        with pg.transaction(force_rollback=True):
            pg.execute("SELECT orrery_internal.begin_write()")
            pg.execute(r"""
                INSERT INTO steps(id,agent,prompt,output_schema,workspace,revision,worktree,done_value,
                    read_only,owned,gate,gate_limit,started,checks,result,status,end_value,reason,ended)
                VALUES ('s','','','','','','','',false,'','',0,1,'',
                    '{"summary":"ok","detail":"a\u0000b"}','','','',2)
            """)
            self.assertEqual(pg.execute("SELECT summary FROM step_listings WHERE id='s'").fetchone(), ("ok",))

    def test_plan_evidence_link_with_binary_output(self):
        pg = self.connect()
        with pg.transaction(force_rollback=True):
            pg.execute("SELECT orrery_internal.begin_write()")
            pg.execute(r"""
                INSERT INTO delivery_plans(contract,revision,version,body)
                VALUES ('c',1,1,'{"changes":[{"id":"e","target":"test"}],"other":"a\u0000b"}');
                INSERT INTO delivery_changes(change_id,contract,revision,version,number,colour_index,
                    authorized_version,authorized_plan) VALUES ('e','c',1,1,1,0,1,1);
                INSERT INTO epic_requirements(epic,position,id,text,evidence,kind) VALUES ('e',1,'R','','','');
                INSERT INTO evidence_runs(id,epic,item,revision,phase,source,state,spec,created)
                VALUES ('run','e','R','','green','captured','ended','{}',1)
            """)
            row = pg.execute("SELECT requirement,target FROM delivery_proofs WHERE run='run'").fetchone()
            self.assertEqual(row, ("R", "test"))

    def test_receipt_prompt_and_recovery(self):
        proof, client = self.connect(), self.connect()

        def run(name, *args):
            return client.execute(self.queries[name], args)

        with proof.transaction(force_rollback=True):
            proof.execute("SELECT orrery_internal.begin_write('proof')")
            proof.execute(self.queries["InsertProofWrite"], ("change", "proof", "digest", 0, "{}"))
            # Waking a verifying delivery updates attention in the same proof transaction.
            proof.execute("""
                INSERT INTO delivery_attention VALUES ('contract',1,'verifying','{}','',0)
                ON CONFLICT (contract) DO UPDATE SET generation=EXCLUDED.generation""")
            client.execute("SET lock_timeout='250ms'")
            with client.transaction():
                client.execute("SELECT orrery_internal.begin_write('receipt')")
                for seq, key in enumerate(("z", "a"), 1):
                    run("InsertClientMessage", key, "device", seq, "say", "session:s",
                        b"\x00\xff", 1, "sent", 1, "", "", None, 0, 1)
                client.execute("SELECT orrery_internal.finish_write()")
            pending = run("ListPendingClientMessages")
            rows = [dict(zip((c.name for c in pending.description), row)) for row in pending]
            self.assertEqual([(r["id"], r["body"], r["result"]) for r in rows],
                             [("z", b"\x00\xff", None), ("a", b"\x00\xff", None)])
            with client.transaction():
                client.execute("SELECT orrery_internal.begin_write('prompt')")
                run("InsertEnginePromptEvent", "s", 1, '{"text":"hello","promptId":"z","sender":"owner"}', "w")
                run("InsertPromptState", "s", "w", "queued")
                delta = client.execute("SELECT orrery_internal.finish_write()").fetchone()[0]
            self.assertEqual(delta, {"seq": 1, "sessions": ["s"], "epics": []})
            self.assertEqual(run("ListOwedPrompts", "s").fetchall(), [("w", "z", "hello")])
            with client.transaction():
                client.execute("SELECT orrery_internal.begin_write('prompt')")
                run("InsertEngineTurnEndedEvent", "s", 2, "{}", '["w"]')
                client.execute("SELECT orrery_internal.finish_write()")
            self.assertEqual(run("ListOwedPrompts", "s").fetchall(), [])


if __name__ == "__main__":
    unittest.main()

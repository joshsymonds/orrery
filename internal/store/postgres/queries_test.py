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

    def test_standalone_step(self):
        pg = self.connect()

        def rows(name, *args):
            cursor = pg.execute(self.queries[name], args)
            return [dict(zip((c.name for c in cursor.description), row)) for row in cursor]

        with pg.transaction(force_rollback=True):
            pg.execute("SELECT orrery_internal.begin_write()")
            pg.execute("""
                INSERT INTO sessions (id,server,pane,kind,harness,model)
                VALUES ('s','','','step','claude','opus')""")
            started = {
                "id": "s", "agent": "builder", "prompt": "Build it", "output_schema": '{"type":"object"}',
                "workspace": "/repo", "revision": "rev", "worktree": "/tree", "checkout_head": "head",
                "checkout_hash": "hash", "done_value": "done", "read_only": False, "scratch": False,
                "owned": '["a.go"]', "unowned": 0, "started": 1, "loop_stage": "working", "loop_stage_from": 1,
                "agents": "{}", "caller": "caller", "host": "h", "purpose": "Build", "role": "writer",
                "prompt_bytes": 8, "prompt_sections": "[]",
            }
            pg.execute(self.queries["InsertStep"], tuple(started.values()))
            [step] = rows("GetStep", "s")
            self.assertEqual({key: step[key] for key in started}, started)
            self.assertEqual((step["checks"], step["result"], step["end_value"], step["harness"], step["model"]),
                             ("[]", "", "", "claude", "opus"))
            self.assertEqual([row["id"] for row in rows("ListOpenSteps")], ["s"])
            self.assertEqual(rows("ListPendingCallerSteps", "caller"), [])

            # The listing's summary survives a zero byte elsewhere in the result.
            result = r'{"summary":"ok","detail":"a\u0000b"}'
            checks = '[{"name":"test","passed":true}]'
            pg.execute(self.queries["UpdateStepReturn"], (result, checks, "s"))
            pg.execute(self.queries["UpdateStepEnd"], ("done", "done", "", "", 2, "s"))
            self.assertEqual(rows("ListOpenSteps"), [])
            [ended] = rows("ListPendingCallerSteps", "caller")
            self.assertEqual((ended["id"], ended["result"], ended["checks"], ended["ended"]),
                             ("s", result, checks, 2))
            [listing] = rows("ListCallerStepListings", "caller")
            self.assertEqual((listing["summary"], listing["checks"], listing["loop_stage"], listing["host"],
                              listing["harness"], listing["model"]),
                             ("ok", checks, "working", "h", "claude", "opus"))

            # Once the caller is told of the end, the step is no longer pending.
            pg.execute(self.queries["InsertCallerEvent"], ("step:s", "caller", 3))
            self.assertEqual(rows("ListPendingCallerSteps", "caller"), [])

    def test_recovery_skips_history_without_queued_writes(self):
        pg = self.connect()
        with pg.transaction(force_rollback=True):
            pg.execute("SELECT orrery_internal.begin_write()")
            pg.execute("""
                INSERT INTO events(session_id,kind,at,payload,write_id)
                SELECT 'long','engine_prompt',i,'{"sender":"owner"}',i::text
                FROM generate_series(1,100) AS i;
                INSERT INTO prompt_states(session_id,write_id,state)
                SELECT 'long',i::text,state FROM generate_series(1,100) AS i
                CROSS JOIN (VALUES ('queued'),('started')) AS states(state)
                ORDER BY i, state;
                INSERT INTO prompt_states(session_id,write_id,state) VALUES ('other','1','queued');
                ANALYZE events;
                ANALYZE prompt_states
            """)
            query = self.queries["ListOwedPrompts"]
            self.assertEqual(pg.execute(query, ("long",)).fetchall(), [])
            pg.execute("PREPARE recovery(text) AS " + query)
            for mode in ("force_generic_plan", "force_custom_plan"):
                with self.subTest(mode=mode):
                    pg.execute("SET LOCAL plan_cache_mode=" + mode)
                    plan = pg.execute("EXPLAIN (ANALYZE, FORMAT JSON, TIMING OFF) "
                                      "EXECUTE recovery('long')").fetchone()[0][0]["Plan"]
                    nodes = [plan]
                    while nodes:
                        node = nodes.pop()
                        if node.get("Relation Name") == "events":
                            self.assertEqual(node["Actual Loops"], 0, node)
                        nodes.extend(node.get("Plans", []))

    def test_receipt_prompt_and_recovery(self):
        blocker, client = self.connect(), self.connect()

        def run(name, *args):
            return client.execute(self.queries[name], args)

        client.execute("SET lock_timeout='250ms'")
        # A receipt commits while a prompt transaction is still open.
        with blocker.transaction(force_rollback=True):
            blocker.execute("SELECT orrery_internal.begin_write('prompt')")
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
        self.assertEqual(delta, {"seq": 1, "sessions": ["s"]})
        self.assertEqual(run("ListOwedPrompts", "s").fetchall(), [("w", "z", "hello")])
        with client.transaction():
            client.execute("SELECT orrery_internal.begin_write('prompt')")
            run("InsertEngineTurnEndedEvent", "s", 2, "{}", '["w"]')
            client.execute("SELECT orrery_internal.finish_write()")
        self.assertEqual(run("ListOwedPrompts", "s").fetchall(), [])


if __name__ == "__main__":
    unittest.main()

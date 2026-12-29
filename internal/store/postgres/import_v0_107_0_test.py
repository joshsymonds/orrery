"""Rehearse the one-time import from the actual v0.107.0 provisioner and SQL."""
import hashlib
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

from cutover import Copy, stopped_control, verify_endpoint

HERE = Path(__file__).resolve().parent
IMPORT = HERE / "import_v0_107_0.sh"


def tree(data):
    return {p.relative_to(data): (p.stat().st_mode, hashlib.sha256(p.read_bytes()).digest() if p.is_file() else None)
            for p in data.rglob("*")}


class ImportTest(unittest.TestCase):
    def setUp(self):
        private = tempfile.TemporaryDirectory(dir=os.environ.get("VADA_TEST_PG_TMPDIR", "/tmp"))
        self.addCleanup(private.cleanup)
        self.root = Path(private.name)
        self.env = {k: v for k, v in os.environ.items() if not k.startswith("PG")}
        self.env.update(LC_ALL="C", PGHOST=private.name)
        self.source = self.root / "original/pgdata"
        self.stage = self.root / "new"
        previous = os.environ.get("VADA_TEST_PREVIOUS_POSTGRES")
        for name in ("provision.sh", "baseline.sql", "changes.sql", "roles.sql"):
            if previous:
                data = (Path(previous) / name).read_bytes()
            else:
                data = subprocess.check_output(
                    ["git", "show", f"v0.107.0:internal/store/postgres/{name}"], cwd=HERE)
            (self.root / name).write_bytes(data)
        self.run_pg("bash", self.root / "provision.sh", self.source.parent)
        self.start(self.source)
        self.system = self.sql("SELECT system_identifier FROM pg_control_system()")

    def run_pg(self, *args):
        return subprocess.check_output(args, env=self.env, text=True).strip()

    def start(self, data):
        self.run_pg("pg_ctl", "-D", data, "-w", "-l", self.root / "log", "start", "-o", f"-k {self.root}")
        self.addCleanup(self.stop, data)

    def stop(self, data):
        if (data / "postmaster.pid").exists():
            self.run_pg("pg_ctl", "-D", data, "-w", "-m", "fast", "stop")

    def sql(self, statement, database="orrery", role="owner"):
        return self.run_pg("psql", "-XAtqw", "-v", "ON_ERROR_STOP=1", "-d", database,
                           "-U", f"{database}_{role}", "-c", statement)

    def test_import(self):
        self.sql(r"""
            BEGIN;
            SELECT orrery_internal.begin_write();
            INSERT INTO sessions (id, server, pane, kind, state, host, native_thread, replay_from)
                VALUES ('chat','local','%1','engine','working','node','thread',17),
                       ('work','local','%2','step','working','node','worker',0);
            INSERT INTO steps (id,agent,prompt,output_schema,workspace,revision,worktree,done_value,
                               read_only,owned,started,checks,result,status,end_value,reason,ended,caller)
                VALUES ('work','agent','pending','{}','/repo','rev','/tree','done',
                        false,'[]',6,'[]','','running','','',0,'chat');
            INSERT INTO session_placement_reasons VALUES ('chat','chosen');
            INSERT INTO events(session_id,kind,at,payload,write_id)
                VALUES ('chat','engine_prompt',7,'{"text":"orrery_internal.orrery"}','pending');
            INSERT INTO device_inbox(device,kind,item,queued) VALUES ('phone','alert','first',8);
            INSERT INTO deliveries VALUES ('project',1,'\x00ff',false);
            INSERT INTO delivery_history VALUES ('project',1,'\x00ff');
            INSERT INTO delivery_outputs VALUES ('project','release','\xff00');
            INSERT INTO orrery_internal.commit_tokens VALUES ('receipt');
            UPDATE orrery_internal.stream_heads SET high=50 WHERE stream='events';
            SELECT orrery_internal.finish_write();
            COMMIT;
        """, role="writer")
        self.stop(self.source)
        control = stopped_control(self.source)
        # Stale external paths must never redirect the staged server to the original.
        with (self.source / "postgresql.auto.conf").open("a") as config:
            config.write(f"data_directory = '{self.source}'\n")
        before = tree(self.source)
        self.run_pg("bash", IMPORT, self.source, self.stage, self.system)
        self.assertEqual(tree(self.source), before)
        target = self.stage / "pgdata"
        self.assertEqual((self.stage / "verified").read_text().split()[0], stopped_control(target).hex())
        self.assertEqual((self.stage / "source-system").read_text().strip(), self.system)
        self.assertEqual((self.stage / "source-control").read_text().split()[0], control.hex())
        self.assertEqual((self.stage / "added").read_text(), "")
        copied = (self.stage / "copied").read_text().splitlines()
        self.assertEqual(len(copied), 46)
        self.assertIn("vada_internal.commit_tokens 1 ", "\n".join(copied))
        self.assertIn("vada_internal.stream_heads 2 ", "\n".join(copied))
        self.assertFalse((self.stage / "source").exists())

        locator = self.root / "store.postgres"
        locator.write_text(json.dumps(dict(Socket=str(self.root), Database="vada",
                                           Reader="vada_reader", Writer="vada_writer")))
        copy = Copy(self.source, control, target, (self.stage / "image").read_text().split()[0], locator.read_bytes())
        self.start(target)
        identity = verify_endpoint(locator, copy)
        self.assertNotEqual(identity["system"], self.system)
        digest = hashlib.sha256((HERE / "baseline.sql").read_bytes() + b"\0" + (HERE / "changes.sql").read_bytes())
        self.assertEqual(identity["schema"], "1 " + digest.hexdigest())
        self.assertEqual(self.sql("""
            SELECT datname FROM pg_database WHERE datname='orrery';
            SELECT rolname FROM pg_roles WHERE rolname LIKE 'orrery%';
            SELECT nspname FROM pg_namespace WHERE nspname='orrery_internal';
        """, "vada"), "")
        self.assertEqual(self.sql("""
            SELECT state,host,native_thread,replay_from,placement_reason FROM placed_sessions WHERE id='chat';
            SELECT id,caller,started FROM pending_steps;
            SELECT seq,payload,write_id FROM events;
            SELECT d.data,h.data,o.body FROM deliveries d JOIN delivery_history h ON d.id=h.design_id
                JOIN delivery_outputs o ON d.id=o.design_id;
        """, "vada", "reader").splitlines(), [
            "working|node|thread|17|chosen", "work|chat|6",
            '1|{"text":"orrery_internal.orrery"}|pending', r"\x00ff|\x00ff|\xff00"])
        self.assertEqual(self.sql("SELECT token FROM vada_internal.commit_tokens", "vada", "writer"), "receipt")
        self.sql("""
            BEGIN;
            SELECT vada_internal.begin_write();
            INSERT INTO events(session_id,kind,at,payload) VALUES ('chat','reply',8,'{}');
            INSERT INTO device_inbox(device,kind,item,queued) VALUES ('phone','alert','second',9);
            SELECT vada_internal.finish_write();
            COMMIT;
        """, "vada", "writer")
        self.assertEqual(self.sql("SELECT seq FROM events WHERE seq>50", "vada", "reader"), "51")
        self.assertEqual(self.sql("SELECT id,item FROM device_inbox ORDER BY id", "vada", "reader"),
                         "1|first\n2|second")
        self.assertEqual(tree(self.source), before)

    def refuse(self, reason, target=None, system=None):
        target = target or self.stage
        result = subprocess.run(["bash", IMPORT, self.source, target, system or self.system],
                                env=self.env, text=True, capture_output=True)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(reason, result.stderr)
        self.assertFalse(target.exists())

    def test_refusals(self):
        self.refuse("shut down")
        self.sql("UPDATE orrery_internal.controller_schema SET digest=repeat('0',64)")
        self.stop(self.source)
        before = tree(self.source)
        self.refuse("system", system="1234")
        self.refuse("outside", target=self.source / "new")
        link = self.source / "pg_tblspc/1234"
        link.symlink_to(self.root)
        self.refuse("External storage")
        link.unlink()
        self.refuse("v0.107.0")
        self.assertEqual(tree(self.source), before)

    def test_crashed(self):
        self.run_pg("pg_ctl", "-D", self.source, "-w", "-m", "immediate", "stop")
        self.assertFalse((self.source / "postmaster.pid").exists())
        self.refuse("cleanly shut down")

    def test_incomplete_source(self):
        self.sql("DROP TABLE orrery_internal.commit_tokens")
        self.stop(self.source)
        self.refuse("commit_tokens")


if __name__ == "__main__":
    unittest.main()

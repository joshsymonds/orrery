"""Disposable pre-write controls. Run with python3 -B internal/store/postgres/cutover_test.py."""
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import time
import unittest
from unittest.mock import patch

from cutover import Copy, handoff, prepare, stopped_control, verify_endpoint
from serving import Serving

HERE = Path(__file__).resolve().parent


class CutoverFixture(unittest.TestCase):
    def prepare_copy(self, template=None):
        temp = tempfile.TemporaryDirectory(dir="/tmp")
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.env = {k: v for k, v in os.environ.items() if not k.startswith("PG")}
        self.env.update(PGHOST=temp.name, PGUSER="orrery_owner", PGDATABASE="orrery", LC_ALL="C")
        self.source = self.root / "state/pgdata"
        self.locator = self.source.parent / "store.postgres"
        self.directory = self.root / "operation"
        self.directory.mkdir(mode=0o700)
        self.marker = self.directory / "writes-possible"
        if template is None:
            self.run_pg("bash", HERE / "provision.sh", self.source.parent)
        else:
            self.source.parent.mkdir()
            self.clone(template.source, self.source)
        self.locator.write_text(json.dumps(dict(Socket=temp.name, Database="orrery",
                                                Reader="orrery_reader", Writer="orrery_writer")))
        self.target = self.directory / "copy/pgdata"
        self.wrong = self.root / "wrong/pgdata"
        self.addCleanup(self.cleanup_clusters)
        self.start(self.source)
        if template is None:
            self.sql("DROP TABLE scheduling_records; UPDATE orrery_internal.controller_schema SET digest=repeat('0',64)")
        self.old = self.recover().source_store()
        self.stop(self.source)
        self.recover().stopped()
        if template is None:
            self.copy = prepare(self.locator, self.source, self.target.parent, self.old["system"])
        else:
            self.assertEqual(self.old, template.old)
            self.clone(template.target.parent, self.target.parent)
            self.copy = Copy(self.source, stopped_control(self.source), self.target,
                             template.copy.image, self.locator.read_bytes())

    def clone(self, source, target):
        self.run_pg("cp", "-a", "--reflink=auto", source, target)

    def run_pg(self, *args):
        return subprocess.check_output(args, env=self.env, text=True, stderr=subprocess.STDOUT).strip()

    def sql(self, statement, role="orrery_owner"):
        return self.run_pg("psql", "-XAtq", "-v", "ON_ERROR_STOP=1", "-U", role, "-c", statement)

    def start(self, data):
        self.run_pg("pg_ctl", "-D", data, "-w", "-l", self.root / "log", "start", "-o", "-k " + str(self.root))

    def stop(self, data):
        self.run_pg("pg_ctl", "-D", data, "-w", "-m", "fast", "stop")

    def cleanup_clusters(self):
        for data in (self.source, self.target, self.wrong):
            if (data / "postmaster.pid").exists():
                self.stop(data)

    def recover(self):
        return Serving(self.directory, self.locator, self.source)

    def provision_wrong(self):
        self.run_pg("bash", HERE / "provision.sh", self.wrong.parent)
        return self.wrong


class HandoffTest(CutoverFixture):
    def test_stalled_image_reader(self):
        with tempfile.TemporaryDirectory(dir="/tmp") as directory:
            root = Path(directory)
            locator = root / "store.postgres"
            locator.write_text(json.dumps(dict(Socket=directory, Database="orrery",
                                               Reader="orrery_reader", Writer="orrery_writer")))
            (root / "global").mkdir()
            (root / "global/pg_control").touch()
            copy = Copy(root, stopped_control(root), root, "", locator.read_bytes())
            client = root / "psql"
            shell = shutil.which("sh")
            self.assertIsNotNone(shell)
            client.write_text(f"#!{shell}\necho '{{}}'\nexec sleep 2\n")
            client.chmod(0o700)
            marker = root / "writes-possible"
            returned = root / "returned"
            start = time.monotonic()
            with patch.dict(os.environ, PATH=directory + ":" + os.environ["PATH"]), self.assertRaises(TimeoutError):
                handoff(marker, lambda: verify_endpoint(locator, copy, deadline=time.time() + 0.25),
                        self.fail, returned.touch)
            self.assertLess(time.monotonic() - start, 1.5)
            self.assertFalse(marker.exists())
            self.assertTrue(returned.exists())

    def test_wrong_copy_and_handback(self):
        self.prepare_copy()
        self.start(self.target)
        identity = verify_endpoint(self.locator, self.copy)
        self.assertEqual(identity["system"], self.sql("SELECT system_identifier FROM pg_control_system()"))
        self.assertEqual(identity["database"], "orrery")
        self.sql("SET session_replication_role=replica; UPDATE pending_notice_ids SET high=17")
        with self.assertRaisesRegex(ValueError, "differs"):
            verify_endpoint(self.locator, self.copy)
        self.stop(self.target)

        # A second database with the exact expected schema must fail at
        # the selected endpoint, even if the staging files still check out.
        wrong = self.provision_wrong()
        self.start(wrong)

        def restore():
            self.stop(wrong)
            self.start(self.source)

        with self.assertRaisesRegex(ValueError, "differs"):
            handoff(self.marker, lambda: verify_endpoint(self.locator, self.copy), self.fail, restore)
        self.assertFalse(self.marker.exists())
        self.assertEqual(self.sql("SELECT system_identifier FROM pg_control_system()"), self.old["system"])
        self.assertEqual(self.sql("SELECT high FROM pending_notice_ids"), "0")

    def test_boundary(self):
        for failure, expected in [("verify", ["verify", "handback"]),
                                  ("enable", ["verify", "enable"]), ("", ["verify", "enable"])]:
            with self.subTest(failure=failure), tempfile.TemporaryDirectory() as temp:
                events = []
                marker = Path(temp) / "writes-possible"

                def step(name):
                    events.append(name)
                    if name == failure:
                        raise ValueError(name)

                def attempt():
                    handoff(marker, lambda: step("verify"), lambda: step("enable"), lambda: step("handback"))

                if failure:
                    with self.assertRaises(ValueError):
                        attempt()
                else:
                    attempt()
                if failure != "verify":
                    with self.assertRaises(FileExistsError):
                        attempt()
                self.assertEqual(events, expected)


if __name__ == "__main__":
    unittest.main()

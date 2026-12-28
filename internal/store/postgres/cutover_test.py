"""Disposable pre-write controls. Run with python3 -B internal/store/postgres/cutover_test.py."""
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

from cutover import handoff, prepare, verify_endpoint

HERE = Path(__file__).resolve().parent


class HandoffTest(unittest.TestCase):
    def test_wrong_copy_and_handback(self):
        with tempfile.TemporaryDirectory(dir="/tmp") as directory:
            root = Path(directory)
            env = {k: v for k, v in os.environ.items() if not k.startswith("PG")}
            env.update(PGHOST=directory, PGUSER="orrery_owner", PGDATABASE="orrery")

            def run(*args):
                return subprocess.check_output(args, env=env, text=True)

            def start(data):
                run("pg_ctl", "-D", data, "-w", "-l", root / "log", "start", "-o", "-k " + directory)

            def stop(data):
                run("pg_ctl", "-D", data, "-w", "-m", "fast", "stop")

            def sql(statement):
                return run("psql", "-XAtq", "-v", "ON_ERROR_STOP=1", "-c", statement).strip()

            locator = root / "store.postgres"
            locator.write_text(json.dumps(dict(Socket=directory, Database="orrery",
                                               Reader="orrery_reader", Writer="orrery_writer")))
            old, stage = root / "old" / "pgdata", root / "stage"
            run("bash", HERE / "provision.sh", old.parent)
            start(old)
            try:
                sql("DROP TABLE scheduling_records; UPDATE orrery_internal.controller_schema "
                    "SET digest=repeat('0',64)")
                source = sql("SELECT system_identifier FROM pg_control_system()")
            finally:
                stop(old)
            copy = prepare(locator, old, stage, source)
            target = stage / "pgdata"
            start(target)
            try:
                identity = verify_endpoint(locator, copy)
                self.assertEqual(identity["system"], sql("SELECT system_identifier FROM pg_control_system()"))
                self.assertEqual(identity["database"], "orrery")
                sql("SET session_replication_role=replica; UPDATE pending_notice_ids SET high=17")
                with self.assertRaisesRegex(ValueError, "differs"):
                    verify_endpoint(locator, copy)
            finally:
                stop(target)

            # A second database with the exact expected schema must fail at
            # the selected endpoint, even if the staging files still check out.
            wrong = root / "wrong" / "pgdata"
            run("bash", HERE / "provision.sh", wrong.parent)
            start(wrong)
            serving = [wrong]

            def restore():
                stop(wrong)
                serving.clear()
                start(old)
                serving.append(old)

            try:
                marker = root / "writes-possible"
                with self.assertRaisesRegex(ValueError, "differs"):
                    handoff(marker, lambda: verify_endpoint(locator, copy), self.fail, restore)
                self.assertFalse(marker.exists())
                self.assertEqual(sql("SELECT system_identifier FROM pg_control_system()"), source)
                self.assertEqual(sql("SELECT high FROM pending_notice_ids"), "0")
            finally:
                for data in serving:
                    stop(data)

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

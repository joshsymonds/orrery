"""Only disposable clusters, with the fixture standing in for the stopped unit."""
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

from cutover import handoff, prepare, verify_endpoint
from serving import Serving

HERE = Path(__file__).resolve().parent


class ServingTest(unittest.TestCase):
    def setUp(self):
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
        self.run_pg("bash", HERE / "provision.sh", self.source.parent)
        self.locator.write_text(json.dumps(dict(Socket=temp.name, Database="orrery",
                                                Reader="orrery_reader", Writer="orrery_writer")))
        self.target = self.directory / "copy/pgdata"
        self.addCleanup(self.cleanup_clusters)
        self.start(self.source)
        self.sql("DROP TABLE scheduling_records; UPDATE orrery_internal.controller_schema SET digest=repeat('0',64)")
        self.old = self.recover().source_store()
        self.stop(self.source)
        self.recover().stopped()
        self.copy = prepare(self.locator, self.source, self.target.parent, self.old["system"])

    def run_pg(self, *args):
        return subprocess.check_output(args, env=self.env, text=True, stderr=subprocess.STDOUT).strip()

    def sql(self, statement, role="orrery_owner"):
        return self.run_pg("psql", "-XAtq", "-v", "ON_ERROR_STOP=1", "-U", role, "-c", statement)

    def start(self, data):
        self.run_pg("pg_ctl", "-D", data, "-w", "-l", self.root / "log", "start", "-o", "-k " + str(self.root))

    def stop(self, data):
        self.run_pg("pg_ctl", "-D", data, "-w", "-m", "fast", "stop")

    def cleanup_clusters(self):
        for data in (self.source, self.target, self.root / "wrong/pgdata"):
            if (data / "postmaster.pid").exists():
                self.stop(data)

    def recover(self):
        return Serving(self.directory, self.locator, self.source)

    def lose_executor(self, committed):
        sys.path.insert(0, str(HERE.parents[2] / "scripts/delivery/probes"))
        self.addCleanup(sys.path.pop, 0)
        import joint
        from joint_test import pair

        root = self.directory
        ops = pair()
        (root / "joint").mkdir()
        joint.freeze(root / "fencing", True)
        joint.freeze(root / "stopped", self.old)
        child = os.fork()
        if not child:
            try:
                executor = joint.Executor(root, ops, self.recover())
                executor.call = lambda host, verb: None

                def stage():
                    executor.db.activate(self.target)
                    identity = verify_endpoint(self.locator, self.copy)
                    executor.record_verified(identity)
                    if not committed:
                        os._exit(7)
                    return identity

                handoff(self.marker, stage, lambda: os._exit(7), self.fail)
            finally:
                os._exit(1)
        self.assertEqual(os.waitstatus_to_exitcode(os.waitpid(child, 0)[1]), 7)
        self.assertEqual(self.marker.exists(), committed)
        self.assertFalse((root / "selected").exists())
        # The service manager cleans up the executor's temporary postmaster.
        self.stop(self.target)
        self.assertFalse((self.root / ".s.PGSQL.5432").exists())
        executor = joint.Executor(root, ops, self.recover())
        self.calls = []

        def dispatch(host, verb):
            self.calls.append((host, verb))
            if verb == "commit":
                executor.db.verify_fence()
            if verb == "start" and host == joint.HOSTS[-1]:
                self.start(self.source)
                executor.db.verify_started()

        executor.call = dispatch
        return executor

    def test_loss_before_marker(self):
        executor = self.lose_executor(False)
        lock = self.root / ".s.PGSQL.5432.lock"
        lock.touch()
        with self.assertRaisesRegex(ValueError, "occupied"):
            executor.run()
        lock.unlink()
        executor.run()
        self.assertTrue((self.directory / "returned").exists())
        self.assertFalse(self.marker.exists())
        self.assertFalse(self.source.is_symlink())
        self.assertEqual(self.sql("SELECT system_identifier FROM pg_control_system()"), self.old["system"])
        self.assertEqual(self.sql("SELECT 1", "orrery_writer"), "1")

    def test_loss_after_marker(self):
        inode = self.source.stat().st_ino
        executor = self.lose_executor(True)
        with self.assertRaisesRegex(ValueError, "forward recovery"):
            executor.db.handback()
        with patch.object(executor, "call", side_effect=ValueError("lost fence")):
            with self.assertRaisesRegex(ValueError, "lost fence"):
                executor.run()
        self.assertFalse((self.target / "postmaster.pid").exists())
        with patch("coordinated.check") as checks:
            executor.run()
        self.assertEqual([c.args[2] for c in checks.call_args_list], ["controller", "follow"])
        self.assertTrue((self.directory / "finished").exists())
        self.assertEqual([v for _, v in self.calls if v in ("commit", "start", "handback")],
                         ["commit", "commit", "start", "start"])
        self.assertEqual(self.source.resolve(), self.target)
        old, = self.source.parent.glob("pgdata.before-*")
        self.assertEqual(old.stat().st_ino, inode)
        self.assertEqual(self.sql("SELECT 1", "orrery_writer"), "1")

    def test_loss_with_changed_image(self):
        executor = self.lose_executor(True)
        self.start(self.target)
        self.sql("SET session_replication_role=replica; UPDATE pending_notice_ids SET high=17")
        self.stop(self.target)
        with self.assertRaisesRegex(ValueError, "differs"):
            executor.run()
        self.assertFalse(self.source.is_symlink())
        self.assertFalse(any(v in ("commit", "start", "handback") for _, v in self.calls))

    def test_enable(self):
        inode = self.source.stat().st_ino
        self.recover().activate(self.copy.target)
        with self.assertRaises(subprocess.CalledProcessError) as refused:
            self.sql("SELECT 1", "orrery_writer")
        self.assertIn("pg_hba.conf rejects", refused.exception.output)
        self.assertEqual(self.sql("SELECT 1", "orrery_reader"), "1")
        with self.assertRaises(ValueError):
            self.recover().enable()
        self.recover().verify_fence()

        def enable():
            with self.assertRaises(ValueError):
                self.recover().handback()
            with patch("serving.exchange", side_effect=InterruptedError), self.assertRaises(InterruptedError):
                self.recover().enable()
            self.assertEqual(self.source.stat().st_ino, inode)
            with self.assertRaises(ValueError):
                self.recover().handback()
            self.recover().enable()

        identity = handoff(self.marker, lambda: verify_endpoint(self.locator, self.copy), enable, self.fail)
        self.recover().enable()  # lost reply
        self.assertEqual(self.source.resolve(), self.target)
        self.assertTrue(any(p.lstat().st_ino == inode for p in self.source.parent.iterdir()))
        (self.directory/"verified").write_text(json.dumps(identity))
        self.start(self.source)
        self.recover().verify_started()
        self.assertEqual(self.sql("SELECT system_identifier FROM pg_control_system()"), identity["system"])
        self.assertEqual(self.sql("SELECT 1", "orrery_writer"), "1")
        with self.assertRaises(ValueError):
            self.recover().handback()

    def test_handback(self):
        wrong = self.root / "wrong/pgdata"
        self.run_pg("bash", HERE / "provision.sh", wrong.parent)
        with self.assertRaises(ValueError):
            self.recover().activate(wrong)
        self.recover().activate(self.target)
        original = self.locator.read_bytes()
        self.locator.write_bytes(original + b" ")
        with self.assertRaises(ValueError):
            self.recover().handback()
        self.locator.write_bytes(original)
        moved = self.source.with_name("original")
        self.source.rename(moved)
        self.source.symlink_to(moved)
        with self.assertRaises(ValueError):
            self.recover().handback()
        self.source.unlink()
        moved.rename(self.source)
        self.sql("SET session_replication_role=replica; UPDATE pending_notice_ids SET high=17")
        with self.assertRaisesRegex(ValueError, "differs"):
            handoff(self.marker, lambda: verify_endpoint(self.locator, self.copy), self.fail, self.recover().handback)
        self.recover().handback()
        self.start(self.source)
        self.recover().verify_started()
        self.assertEqual(self.sql("SELECT system_identifier FROM pg_control_system()"), self.old["system"])
        self.stop(self.source)
        with self.assertRaisesRegex(ValueError, "control changed"):
            self.recover().handback()

    def test_substitution(self):
        self.recover().activate(self.target)
        self.stop(self.target)
        wrong = self.root / "wrong/pgdata"
        self.run_pg("bash", HERE / "provision.sh", wrong.parent)
        self.start(wrong)
        for check in (self.recover().verify_fence, self.recover().handback):
            with self.assertRaises(ValueError):
                check()
            self.assertEqual(self.sql("SELECT 1"), "1")
        self.stop(wrong)
        self.start(self.target)  # same data, new postmaster without the fence
        with self.assertRaises(ValueError):
            self.recover().handback()
        self.assertEqual(self.sql("SELECT 1", "orrery_writer"), "1")


if __name__ == "__main__":
    unittest.main()

"""Only disposable clusters, with the fixture standing in for the stopped unit."""
import json
import os
from pathlib import Path
import subprocess
import sys
import unittest
from unittest.mock import patch

from cutover import handoff, verify_endpoint
from cutover_test import CutoverFixture
from serving import Serving

HERE = Path(__file__).resolve().parent


class ServingTest(CutoverFixture):
    @classmethod
    def setUpClass(cls):
        cls.template = CutoverFixture()
        cls.addClassCleanup(cls.template.doCleanups)
        cls.template.prepare_copy()

    def setUp(self):
        self.prepare_copy(self.template)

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

    def test_stalled_image_handback(self):
        sys.path.insert(0, str(HERE.parents[2] / "scripts/delivery/probes"))
        self.addCleanup(sys.path.pop, 0)
        import joint
        from joint_test import pair

        ops = pair()
        ops[0]["permit"]["expires"] = 40000
        executor = joint.Executor(self.directory, ops, self.recover())
        joint.freeze(self.directory / "fencing", True)
        joint.freeze(self.directory / "stopped", self.old)
        executor.db.activate(self.target)

        # Advance both clocks by the entire reader timeout. Keep the real
        # dispatch expiry checks and database handback, simulate host replies.
        def expire(seconds, callback):
            clock.time.return_value += seconds
            callback()
            return timer.return_value

        def verify():
            return verify_endpoint(self.locator, self.copy, deadline=executor.deadline)

        with patch("cutover.time") as clock, patch.object(joint, "time", clock), \
                patch("cutover.Timer") as timer, patch.object(joint, "subprocess") as hosts:
            clock.time.return_value = 0
            timer.side_effect = expire
            with self.assertRaisesRegex(TimeoutError, "image read timed out"):
                handoff(self.marker, verify, self.fail, executor.handback_if_fenced)
            self.assertEqual(clock.time.return_value, 20)
            self.assertEqual([call.args[0][-1] for call in hosts.run.call_args_list],
                             ["inspect"] * 2 + ["handback"] * 2 + ["check", "check", "start"] * 2 + ["return"] * 2)
        self.assertFalse(self.marker.exists())
        self.assertTrue(joint.read(self.directory / "returned"))
        self.start(self.source)
        executor.db.verify_started()

    def test_loss_before_start(self):
        with patch.object(Serving, "_start_fenced", side_effect=InterruptedError), self.assertRaises(InterruptedError):
            self.recover().activate(self.target)
        pid = self.target / "postmaster.pid"
        pid.touch()
        try:
            with self.assertRaisesRegex(ValueError, "unconfirmed"):
                self.recover().handback()
        finally:
            pid.unlink()
        self.recover().handback()
        self.start(self.source)
        self.recover().verify_started()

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
        self.sql("SET session_replication_role=replica; UPDATE pending_notice_ids SET high=1")
        with self.assertRaisesRegex(ValueError, "differs"):
            self.recover().verify_started()
        self.sql("SET session_replication_role=replica; UPDATE pending_notice_ids SET high=0")
        self.recover().verify_started()
        self.assertEqual(self.sql("SELECT system_identifier FROM pg_control_system()"), identity["system"])
        # Replay after a lost start reply can see new controller writes.
        self.sql("BEGIN; SELECT orrery_internal.begin_write(); INSERT INTO host_reports VALUES ('node',17,''); "
                 "SELECT orrery_internal.finish_write(); COMMIT", "orrery_writer")
        self.recover().verify_started()
        self.assertEqual(self.sql("SELECT heard FROM host_reports WHERE host='node'"), "17")
        self.sql("UPDATE orrery_internal.controller_schema SET digest=repeat('0',64)")
        with self.assertRaisesRegex(ValueError, "verified store"):
            self.recover().verify_started()
        self.assertEqual(self.sql("SELECT 1", "orrery_writer"), "1")
        with self.assertRaises(ValueError):
            self.recover().handback()

    def test_handback(self):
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
        wrong = self.provision_wrong()
        with self.assertRaisesRegex(ValueError, "operation's copy"):
            self.recover().activate(wrong)
        self.recover().activate(self.target)
        self.stop(self.target)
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

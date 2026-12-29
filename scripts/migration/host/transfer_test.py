"""Only temporary roots, synthetic receipts and local fixture sockets."""

import fcntl
import os
from pathlib import Path
import socket
import tempfile
import unittest
from unittest.mock import patch

import transfer


class HostTransfer(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory(dir="/dev/shm" if os.access("/dev/shm", os.W_OK) else "/tmp")
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        parents = [self.root / name for name in ("state", "config", "run")]
        for path in parents:
            path.mkdir(mode=0o700)
        self.host = transfer.Transfer(*parents)
        self.old = self.host.old
        self.old.mkdir(mode=0o700)
        self.new = self.host.new

    def ended(self):
        path = self.old / "holders" / "ended"
        path.mkdir(parents=True, mode=0o700)
        # v2 Exit(reason=exited, stdout_end=13), after ack trimmed offset 0.
        for name, data in {"wire": b"2", "holder.lock": b"", "exit.json": b"\x0a\x06exited\x20\x0d",
                           "stdout-%020d" % 4: b"more", "stdout-%020d" % 8: b"tail\n"}.items():
            (path / name).write_bytes(data)
        with socket.socket(socket.AF_UNIX) as stale:
            stale.bind(str(path / "holder.sock"))
        return path

    def test_copy_keeps_originals_and_excludes_database_and_endpoints(self):
        ended = self.ended()
        self.host.config.mkdir()
        (self.host.config / "hosts.toml").write_text('[hosts]\n')
        self.host.run.mkdir()
        with socket.socket(socket.AF_UNIX) as stale:
            stale.bind(str(self.host.run / "orreryd.sock"))
        for name in ("pgdata", "pgdata.before-x", "orrery.db.postgres", "orrery.db", "other"):
            (self.old / name).symlink_to(self.root / "absent")
        files = ["fleet/started/41", "fleet/done/41", "fleet/session-dirs", "tabs/desk",
                 "push.json", "archive.jsonl", "ledger.db", "ledger.db-wal", "notices.jsonl",
                 "delivery/commands/exec/request", "delivery/commands/exec/receipt",
                 "delivery/profiles/private", "codex-home/sessions/thread.jsonl"]
        for name in files:
            path = self.old / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_bytes(name.encode() + b"\x00\xff")
            path.chmod(0o600)
        (self.old / "codex-home").chmod(0o700)
        (self.old / "codex-home/auth.json").symlink_to(self.root / "personal-login")
        data = self.host.plan(False)
        self.assertFalse(self.new.exists())
        self.host.apply(data)
        self.assertEqual(data["phase"], "ready")
        self.assertEqual(data["sessions"]["ended"]["start"], 4)
        self.assertEqual((self.host.new_config / "hosts.toml").read_text(), '[hosts]\n')
        self.assertEqual(list(self.host.new_run.iterdir()), [])
        self.assertTrue((self.host.run / "orreryd.sock").is_socket())
        self.assertTrue((ended / "holder.sock").is_socket())
        self.assertFalse((self.new / "holders/ended/holder.sock").exists())
        self.assertEqual((self.new / "holders/ended/exit.json").read_bytes(), (ended / "exit.json").read_bytes())
        self.assertEqual(os.readlink(self.new / "codex-home/auth.json"), str(self.root / "personal-login"))
        for name in data["retained"]:
            self.assertTrue((self.old / name).is_symlink())
            self.assertFalse(transfer.present(self.new / name))
        for name in files:
            path = self.new / name
            self.assertEqual(path.read_bytes(), (self.old / name).read_bytes())
            self.assertFalse(path.samefile(self.old / name))
            self.assertEqual(path.stat().st_mode & 0o777, 0o600)

        setting = self.host.new_config / "hosts.toml"
        setting.write_text("[other]\n")
        with self.assertRaisesRegex(ValueError, "changed file"):
            self.host.verify(data)
        setting.write_text("[hosts]\n")
        (self.new / "fleet/done/41").write_bytes(b"changed")
        with self.assertRaisesRegex(ValueError, "changed file"):
            self.host.verify(data)

    def test_managed_config_and_cold_copy_refusals(self):
        self.host.new_config.mkdir()
        self.host.config.mkdir()
        setting = "role-definitions.toml"
        (self.host.new_config / setting).write_bytes(b"managed")
        (self.host.config / setting).write_bytes(b"source")
        (self.old / "fleet").symlink_to(self.host.config)
        with self.assertRaisesRegex(ValueError, "unexpected state link"):
            self.host.plan(True)
        (self.old / "fleet").unlink()
        self.host.apply(self.host.plan(True))
        self.assertEqual((self.host.new_config / setting).read_bytes(), b"managed")
        self.assertEqual((self.host.config / setting).read_bytes(), b"source")

    def test_rejects_unavailable_or_ambiguous_sessions(self):
        path = self.ended()
        for name, bad, reason in [("wire", b"1", "wire"), ("exit.json", b"", "invalid exit"),
                                  ("stdout-%020d" % 4, b"x", "gap"), ("exit.json", None, "without exit")]:
            with self.subTest(reason=reason):
                target = path / name
                saved = target.read_bytes()
                if bad is None:
                    target.unlink()
                else:
                    target.write_bytes(bad)
                with self.assertRaisesRegex(ValueError, reason):
                    self.host.plan(False)
                target.write_bytes(saved)
        path.chmod(0o755)
        with self.assertRaisesRegex(ValueError, "unsafe directory"):
            self.host.plan(False)
        self.assertFalse(self.new.exists())

    def test_refuses_collision_and_active_service(self):
        self.host.new_config.mkdir()
        with self.assertRaisesRegex(ValueError, "destination exists"):
            self.host.plan(False)
        self.host.run.mkdir()
        with socket.socket(socket.AF_UNIX) as active:
            active.bind(str(self.host.run / "sessions.sock"))
            active.listen()
            with self.assertRaisesRegex(ValueError, "still listening"):
                self.host.plan(True)
        self.new.symlink_to(self.old)
        with self.assertRaisesRegex(ValueError, "destination exists"):
            self.host.plan(True)

    def test_refuses_unsettled_commands_and_registered_steps(self):
        job = self.old / "delivery/commands/pending"
        job.mkdir(parents=True)
        (job / "request").touch()
        with self.assertRaisesRegex(ValueError, "unsettled command"):
            self.host.plan(False)
        (job / "receipt").touch()
        with (job / "lock").open("w") as stream:
            fcntl.flock(stream, fcntl.LOCK_EX)
            with self.assertRaisesRegex(ValueError, "lease held"):
                self.host.plan(False)
        (self.old / "step-worktrees/active").mkdir(parents=True)
        with self.assertRaisesRegex(ValueError, "registered steps"):
            self.host.plan(False)

    def test_interrupted_exchange_returns_exact_originals(self):
        names = ("agy-home", "muse-home")
        for name in names:
            (self.old / name).mkdir(mode=0o700)
        data = self.host.plan(False)
        data["copy"] = []
        data["move"] = {name: transfer.directory(self.old / name) for name in names}
        exchange = transfer.exchange

        def interrupt(src, dst):
            if src.name == names[-1]:
                raise OSError("exchange failed")
            exchange(src, dst)

        with patch.object(transfer, "exchange", interrupt):
            with self.assertRaisesRegex(OSError, "exchange failed"):
                self.host.apply(data)
        self.assertEqual(data["phase"], "moving")
        self.assertTrue((self.old / names[0]).is_symlink())
        self.assertTrue((self.new / names[1]).is_symlink())
        self.host.rollback(data)
        for name in names:
            self.assertEqual(transfer.directory(self.old / name), data["move"][name])
            self.assertFalse(transfer.present(self.new / name))


if __name__ == "__main__":
    unittest.main()

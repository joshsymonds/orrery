"""Only disposable local records. No access to user services or fleet commands."""
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import time
import unittest
from unittest.mock import Mock, patch

import joint


def pair():
    package = dict(path="/package", revision="new", narHash="hash")
    ops: list[dict] = [dict(host=h, id=h, rollout="release", package=package, previous="old", desired="new",
                permit=dict(id="permit", expires=int(time.time()+60)*1000), deadline=int(time.time()+60)*1000)
           for h in joint.HOSTS]
    ops[1].update(watch=dict(host=ops[0]["host"], id="armed"),
                  after=[dict(host=ops[0]["host"], operation=ops[0]["id"])])
    return ops


def exercise(root, mode):
    # This process is the independent service. Its submitter has exited.
    def log(line):
        with (root / "trace").open("a") as stream:
            print(line, file=stream)

    db = Mock()
    db.source_store.return_value = dict(system="old")
    db.handback.side_effect = lambda: log("original database")
    db.enable.side_effect = lambda: log("enable")
    op = joint.Executor(root, pair(), db)
    def call(host, verb):
        log(host + " " + verb)
        if verb == "reserve" and host == "ultraviolet":
            if mode == "second reserve":
                raise ValueError(mode)
            if mode == "reserve crash":
                os._exit(7)
        if mode == "hold" and verb == "check" and not db.activate.called:
            raise ValueError(mode)
        if verb == "commit":
            assert (root / "writes-possible").exists()
        if mode == "crash" and verb == "activate":
            os._exit(7)
        if mode == "watch lost" and verb == "check" and db.activate.called and not db.handback.called:
            raise ValueError(mode)
        if mode == "lost enable" and verb == "start":
            raise ValueError(mode)
        if mode == "restart failure" and verb == "start" and host == "ultraviolet":
            raise ValueError(mode)
    op.call = call
    pg = dict(handoff=joint.runpy.run_path(str(joint.ROOT/"internal/store/postgres/cutover.py"))["handoff"], prepare=Mock(return_value=Mock(target=root/"copy/pgdata")),
              verify_endpoint=Mock(return_value=dict(system="new")))
    if mode in ("wrong copy", "restart failure"):
        pg["verify_endpoint"].side_effect = ValueError(mode)
    def check(records, plan, phase, store, deadline):
        log(phase + " " + store["system"])
        if mode == phase:
            raise ValueError(mode)
    with patch.object(joint.coordinated, "check", check), patch.object(joint.runpy, "run_path", return_value=pg):
        try:
            op.run()
        except ValueError as e:
            if str(e) != mode:
                raise
            log("refused")


class SupervisorTest(unittest.TestCase):
    def test_unfenced_abort(self):
        for case in ("second reserve", "reserve crash", "snapshot", "hold"):
            with self.subTest(case=case), tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp)
                p = subprocess.run([sys.executable, "-B", __file__, tmp, case])
                if case == "reserve crash":
                    self.assertEqual(p.returncode, 7)
                    subprocess.run([sys.executable, "-B", __file__, tmp, "restart"], check=True)
                else:
                    self.assertEqual(p.returncode, 0)
                trace = (root/"trace").read_text().splitlines()
                self.assertEqual([line for line in trace if line.endswith(" cancel")],
                                 ["ultraviolet cancel", "vermissian cancel"])
                self.assertTrue((root/"cancelled").exists())
                self.assertNotIn("vermissian fence", trace)
                self.assertNotIn("original database", trace)

    def test_uncertain_fence_and_lost_enable(self):
        for marker in ("fencing", "writes-possible"):
            with self.subTest(marker=marker), tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp)
                joint.freeze(root/"reserving", True)
                joint.freeze(root/marker, True)
                if marker == "writes-possible":
                    joint.freeze(root/"fencing", True)
                    joint.freeze(root/"stopped", True)
                executor = joint.Executor(root, pair(), Mock())
                executor.call = Mock()
                with self.assertRaisesRegex(ValueError, "unproven stop|repair forward"):
                    executor.run()
                executor.call.assert_not_called()
                executor.db.handback.assert_not_called()

    def test_independent(self):
        for case in ("success", "wrong copy", "watch lost", "lost enable", "crash", "restart failure"):
            with self.subTest(case=case), tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp)
                # Use distinct processes to exercise the durable recovery boundary.
                p = subprocess.run([sys.executable, "-B", __file__, tmp, case])
                if case == "crash":
                    self.assertEqual(p.returncode, 7)
                    subprocess.run([sys.executable, "-B", __file__, tmp, "restart"], check=True)
                else:
                    self.assertEqual(p.returncode, 0)
                trace = (root / "trace").read_text().splitlines()
                self.assertIn("snapshot old", trace)
                for index, step in enumerate(trace):
                    if step.endswith((" fence", " start")):
                        self.assertEqual(trace[index-2:index], ["vermissian check", "ultraviolet check"])
                self.assertNotIn("vermissian cancel", trace)
                if case in ("success", "lost enable"):
                    self.assertTrue((root / "writes-possible").exists())
                    self.assertNotIn("original database", trace)
                    self.assertLess(trace.index("ultraviolet commit"), trace.index("enable"))
                    if case == "success":
                        self.assertIn("controller new", trace)
                        self.assertIn("follow new", trace)
                        self.assertIn("ultraviolet finish", trace)
                else:
                    self.assertFalse((root / "writes-possible").exists())
                    self.assertIn("original database", trace)
                    self.assertLess(trace.index("ultraviolet handback"), trace.index("vermissian handback"))
                    self.assertIn("ultraviolet start", trace)
                    if case == "restart failure":
                        self.assertNotIn("vermissian return", trace)
                        self.assertFalse((root/"returned").exists())
                    else:
                        self.assertLess(trace.index("ultraviolet start"), trace.index("vermissian return"))
                        self.assertIn("ultraviolet return", trace)
                        self.assertTrue((root/"returned").exists())
                    self.assertNotIn("enable", trace)

    def test_guard_and_fence(self):
        # The host and its guard see the same request while the independent
        # executor holds its dispatch open. A stale record must not suffice.
        with tempfile.TemporaryDirectory() as tmp:
            state = Path(tmp)
            ops = pair()
            op = ops[1]
            root = state / joint.key(op["rollout"])
            root.mkdir()
            joint.freeze(root/"operations", ops)
            units = {}

            def manager(*args):
                if args[0] == "show":
                    if "MainPID" in args:
                        return str(os.getpid())
                    return f"DropInPaths={units[args[-1]]}\nActiveState=inactive\nMainPID=0"
                if args[0] == "daemon-reload":
                    for path in state.glob(".config/systemd/user/*/90-orrery-joint.conf"):
                        units[path.parent.name[:-2]] = path
                if args[0] == "is-active":
                    return "active"

            def dispatch(host, verb):
                with (root/"dispatch").open("w") as stream:
                    joint.fcntl.flock(stream, joint.fcntl.LOCK_EX)
                    json.dump([os.getpid(),verb,op],stream)
                    stream.flush()
                    joint.host_step(verb,op)

            held = False
            checks = []

            def command(argv, **kwargs):
                verb = next(x[6:] for x in argv if x.startswith("joint-"))
                joint.host_step(verb, op, True)
                if verb == "check":
                    checks.append(verb)
                    if held:
                        raise ValueError("held")
                phase = {"reserve":"reserved", "activate":"activated", "commit":"committed",
                         "check":"ready", "cancel":"cancelled"}[verb]
                return json.dumps(dict(operation=op, phase=phase))

            with patch.object(joint, "STATE",state), patch.object(Path, "home",return_value=state), \
                    patch.object(joint.socket, "gethostname", return_value=op["host"]), \
                    patch.object(joint.subprocess, "check_output", side_effect=command), \
                    patch.object(joint, "systemctl", manager), patch.object(joint, "has_condition",return_value=True):
                step = lambda verb: dispatch(op["host"],verb)
                step("reserve")
                with self.assertRaises(ValueError):
                    joint.host_step("reserve", op, True)
                joint.freeze(root/"reserving", True)
                joint.freeze(root/"fencing", True)
                with self.assertRaisesRegex(ValueError, "unsafe cancellation"):
                    step("cancel")
                held = True
                with self.assertRaisesRegex(ValueError, "held"):
                    step("fence")
                self.assertFalse(units)
                held = False
                step("fence")
                self.assertIn(joint.PG,units)
                step("activate")
                with self.assertRaises(ValueError):
                    step("commit")
                joint.freeze(root/"verified", dict(system="new"))
                (root/"writes-possible").touch()
                with self.assertRaises(ValueError):
                    step("handback")
                step("commit")
                with patch.object(joint,"database") as db:
                    held = True
                    with self.assertRaisesRegex(ValueError, "held"):
                        step("start")
                    self.assertTrue(all(path.exists() for path in units.values()))
                    held = False
                    checks.clear()
                    step("start")
                    self.assertEqual(len(checks), len(units))
                    db.return_value.verify_started.assert_called_once()
                self.assertFalse(any(path.exists() for path in units.values()))

    def test_plan_drift(self):
        for key in ("rollout", "package", "watch", "after"):
            ops = pair()
            ops[1][key] = {}
            with self.assertRaises(ValueError):
                joint.plan_for(ops)


if __name__ == "__main__":
    if len(sys.argv) == 3:
        exercise(Path(sys.argv[1]), sys.argv[2])
    else:
        unittest.main()

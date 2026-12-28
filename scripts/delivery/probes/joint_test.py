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
    # Only crash and restart scenarios require a separate interpreter.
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
    def test_enable_guards(self):
        for failure in ("commit", "inspect", "check", "verify_fence", "enable"):
            with self.subTest(failure=failure), tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp)
                joint.freeze(root/"writes-possible", True)
                joint.freeze(root/"verified", "new")
                executor = joint.Executor(root, pair(), Mock())
                trace = []
                def gate(host, verb):
                    trace.append((host, verb))
                    if verb == failure and host != joint.HOSTS[0]:
                        raise ValueError(failure)
                executor.call = gate
                executor.db.verify_fence.side_effect = lambda: gate("db", "verify_fence")
                executor.db.enable.side_effect = lambda: gate("db", "enable")
                with self.assertRaisesRegex(ValueError, failure):
                    executor.enable()
                gates = [(h, v) for v in ("commit", "inspect", "check") for h in joint.HOSTS]
                gates.extend([("db", "verify_fence"), ("db", "enable")])
                self.assertEqual(trace, gates[:len(trace)])
                self.assertFalse((root/"selected").exists())
                executor.db.handback.assert_not_called()

    def test_selection_crash(self):
        # Use the actual exchange and serving journal. Substitute only the
        # stopped cluster control query, with no running database or services.
        pg = joint.runpy.run_path(str(joint.ROOT/"internal/store/postgres/serving.py"))
        identity = pg["identity"]
        for point in ("before", "after", "changed"):
            with self.subTest(point=point), tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp)
                locator = root/"locator"
                joint.freeze(locator, dict(Socket=tmp, Database="orrery", Writer="orrery_writer",
                                           Reader="orrery_reader"))
                source = root/"pgdata"
                source.mkdir()
                db = pg["Serving"](root, locator, source)
                db.target.mkdir(parents=True)
                previous = root/"pgdata.before-new"
                previous.symlink_to(db.target)
                old = identity(source)
                joint.freeze(db.record, dict(phase="selecting", source=str(source), locator=str(locator),
                                             location=db.location.hex(), selection=old, data=old,
                                             target=identity(db.target), system="new", shutdown="clean"))
                for name in ("fencing", "stopped", "writes-possible"):
                    joint.freeze(root/name, True)
                joint.freeze(root/"verified", dict(system="new"))
                if point != "before":
                    pg["exchange"](previous, source)
                    pg["sync_directory"](root)
                db._control = Mock(return_value=("new", "changed" if point == "changed" else "clean"))
                executor = joint.Executor(root, pair(), db)
                executor.call = Mock()
                with patch.object(joint.coordinated, "check") as probes:
                    if point == "changed":
                        with self.assertRaisesRegex(ValueError, "target changed"):
                            executor.run()
                        probes.assert_not_called()
                        self.assertFalse((root/"selected").exists())
                    else:
                        executor.run()
                        self.assertEqual(identity(previous), old)
                        self.assertEqual(source.readlink(), db.target)
                        self.assertEqual(joint.read(root/"selected"), joint.read(root/"verified"))
                        self.assertTrue(joint.read(root/"finished"))
                        self.assertEqual([c.args[2] for c in probes.call_args_list], ["controller", "follow"])
                verbs = [c.args[1] for c in executor.call.call_args_list]
                self.assertNotIn("handback", verbs)
                self.assertEqual(verbs[:10], ["inspect"]*2 + ["check"]*2 + ["commit"]*2
                                 + ["inspect"]*2 + ["check"]*2)
                self.assertEqual(verbs.count("start"), 0 if point == "changed" else 2)

    def test_expired_dispatch_only_cancels(self):
        with tempfile.TemporaryDirectory() as tmp, patch.object(joint.subprocess, "run") as run:
            executor = joint.Executor(Path(tmp), pair(), Mock())
            executor.deadline = time.time() - 1
            with self.assertRaisesRegex(ValueError, "expired"):
                executor.call(joint.HOSTS[0], "start")
            run.assert_not_called()
            executor.cancel()
            self.assertEqual(run.call_count, 2)
            for call in run.call_args_list:
                self.assertGreater(call.kwargs["timeout"], 0)

    def test_stalled_inspect_leaves_handback_time(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            executor = joint.Executor(root, pair(), Mock())
            for name in ("fencing", "stopped"):
                joint.freeze(root/name, True)
            dispatch = executor.call
            executor.call = Mock()
            handoff = joint.runpy.run_path(str(joint.ROOT/"internal/store/postgres/cutover.py"))["handoff"]
            def stall(argv, **kwargs):
                self.assertEqual(argv[-1], "inspect")
                self.assertLess(kwargs["timeout"], (executor.deadline - time.time()) * 0.6)
                raise subprocess.TimeoutExpired(argv, kwargs["timeout"])
            def stage():
                dispatch(joint.HOSTS[0], "inspect")
            with patch.object(joint.subprocess, "run", stall), self.assertRaises(subprocess.TimeoutExpired):
                handoff(root/"writes-possible", stage, executor.enable, executor.handback_if_fenced)
            executor.db.handback.assert_called_once()
            self.assertTrue(joint.read(root/"returned"))
            self.assertFalse((root/"writes-possible").exists())

    def test_dispatch_timeout(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            executor = joint.Executor(root, pair(), Mock())
            host = joint.HOSTS[0]
            executor.plan["hosts"][host]["shell"] = [sys.executable, "-c", "import time; time.sleep(1)"]
            executor.deadline = time.time() + 0.15
            with self.assertRaises(subprocess.TimeoutExpired):
                executor.call(host, "fence")
            with (root/"dispatch").open() as stream:
                joint.fcntl.flock(stream, joint.fcntl.LOCK_EX | joint.fcntl.LOCK_NB)

    def test_finish_after_lost_reply(self):
        for proof in (None, "other", "new"):
            with self.subTest(proof=proof), tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp)
                for name in ("verified", "selected", "writes-possible", "started"):
                    joint.freeze(root/name, "new" if name in ("verified", "selected") else True)
                if proof:
                    joint.freeze(root/"passed", proof)
                executor = joint.Executor(root, pair(), Mock())
                executor.call = Mock()
                if proof != "new":
                    with self.assertRaises(ValueError):
                        executor.run()
                    executor.call.assert_not_called()
                    continue
                executor.call.side_effect = [OSError("lost finish reply"), None, None]
                with self.assertRaisesRegex(OSError, "lost finish reply"):
                    executor.run()
                self.assertFalse((root/"finished").exists())
                executor.run()
                executor.run()
                self.assertEqual([c.args for c in executor.call.call_args_list],
                                 [("vermissian", "finish"), ("vermissian", "finish"), ("ultraviolet", "finish")])
                self.assertTrue(joint.read(root/"finished"))
                self.assertFalse(executor.db.method_calls)

    def test_unfenced_abort(self):
        for case in ("second reserve", "reserve crash", "snapshot", "hold"):
            with self.subTest(case=case), tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp)
                if case == "reserve crash":
                    p = subprocess.run([sys.executable, "-B", __file__, tmp, case])
                    self.assertEqual(p.returncode, 7)
                    subprocess.run([sys.executable, "-B", __file__, tmp, "restart"], check=True)
                else:
                    exercise(root, case)
                trace = (root/"trace").read_text().splitlines()
                self.assertEqual([line for line in trace if line.endswith(" cancel")],
                                 ["vermissian cancel", "ultraviolet cancel"])
                self.assertTrue((root/"cancelled").exists())
                self.assertNotIn("vermissian fence", trace)
                self.assertNotIn("original database", trace)

    def test_interrupted_cancellation(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            joint.freeze(root/"reserving", True)
            ops = pair()
            joint.freeze(root/"operations", ops)
            executor = joint.Executor(root, ops, Mock())
            calls = []
            def fail_node(host, verb):
                calls.append((host, verb))
                if host == joint.HOSTS[0]:
                    raise OSError("lost node reply")
            executor.call = fail_node
            with self.assertRaises(OSError):
                executor.run()
            self.assertEqual(calls, [("vermissian", "cancel")])
            self.assertFalse((root/"cancelled").exists())
            executor.call = Mock()
            executor.run()
            self.assertEqual(joint.read(root/"cancelled"), ops)
            with patch.object(joint, "STATE", root.parent), patch.object(joint.socket, "gethostname", return_value="ultraviolet"), \
                    patch.object(joint, "key", return_value=root.name):
                joint.attest("cancelled", ops[-1], True)
                with self.assertRaises(ValueError):
                    joint.attest("cancelled", ops[0], True)
                (root/"cancelled").unlink()
                with self.assertRaises(FileNotFoundError):
                    joint.attest("cancelled", ops[-1], True)
            self.assertEqual([call.args for call in executor.call.call_args_list],
                             [("vermissian", "cancel"), ("ultraviolet", "cancel")])

    def test_lost_watch_during_copy(self):
        with tempfile.TemporaryDirectory() as tmp:
            executor = joint.Executor(Path(tmp), pair(), Mock())
            calls = []
            def lost(host, verb):
                calls.append(verb)
                if host == "ultraviolet" and verb == "check":
                    raise ValueError("lost watch")
            executor.call = lost
            with self.assertRaisesRegex(ValueError, "lost watch"):
                executor.activate_fenced("copy")
            self.assertNotIn("activate", calls)
            executor.db.activate.assert_not_called()

    def test_restart_policy(self):
        with tempfile.TemporaryDirectory() as tmp, patch.object(joint, "STATE", Path(tmp)), \
                patch.object(joint.socket, "gethostname", return_value="ultraviolet"), \
                patch.object(joint.json, "load", return_value=pair()), patch.object(joint.subprocess, "run") as run, \
                patch("builtins.print"):
            joint.main("submit")
            self.assertIn("--property=Restart=on-failure", run.call_args.args[0])

    def test_interrupted_unit_release(self):
        with tempfile.TemporaryDirectory() as tmp, patch.object(Path, "home", return_value=Path(tmp)):
            root = Path(tmp)
            fence = joint.Fence("ultraviolet", root)
            stopped, started = [], []
            def manager(verb, *args):
                if verb == "stop":
                    stopped.append(args[-1])
                if verb == "start":
                    started.append(args[-1])
                if verb == "is-active":
                    return "active"
                if verb == "show":
                    path = fence.paths[fence.units.index(args[-1])]
                    return f"DropInPaths={path}\nActiveState=inactive\nMainPID=0"
            def check():
                if stopped:
                    raise ValueError("hold")
            with patch.object(joint, "systemctl", manager), patch.object(joint, "has_condition",return_value=True):
                with self.assertRaisesRegex(ValueError, "hold"):
                    fence.stop(check)
                self.assertEqual(stopped, [fence.units[-1]])
                joint.freeze(root/"boot", Path("/proc/sys/kernel/random/boot_id").read_text())
                def hold_after_release():
                    if not fence.paths[0].exists():
                        raise ValueError("hold after release")
                with self.assertRaisesRegex(ValueError, "hold after release"):
                    fence.start(hold_after_release, Mock())
                self.assertEqual(started, [])
                with self.assertRaisesRegex(ValueError, "hold"):
                    fence.start(Mock(), check)
                self.assertEqual(started, [joint.PG])
                verified = Mock()
                fence.start(Mock(), verified)
                verified.assert_called_once()
                self.assertEqual(started[-len(fence.units):], fence.units)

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
                if case in ("crash", "lost enable", "restart failure"):
                    p = subprocess.run([sys.executable, "-B", __file__, tmp, case])
                    self.assertEqual(p.returncode, 7 if case == "crash" else 0)
                    if case == "crash":
                        subprocess.run([sys.executable, "-B", __file__, tmp, "restart"], check=True)
                else:
                    exercise(root, case)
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
                    if case == "lost enable":
                        subprocess.run([sys.executable, "-B", __file__, tmp, "restart"], check=True)
                        recovered = (root/"trace").read_text().splitlines()
                        self.assertNotIn("original database", recovered)
                        self.assertEqual(recovered.count("enable"), 1)
                        self.assertTrue((root/"finished").exists())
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
                        subprocess.run([sys.executable, "-B", __file__, tmp, "restart"], check=True)
                        recovered = (root/"trace").read_text().splitlines()
                        self.assertEqual(recovered.count("original database"), 1)
                        self.assertTrue((root/"returned").exists())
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
            events = []

            def manager(*args):
                if args[0] in ("stop", "start"):
                    events.append(args[:2])
                if args[0] == "daemon-reload":
                    events.append(("reload",))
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
                    events.append(("check",))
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
                events.clear()
                step("fence")
                self.assertIn(joint.PG,units)
                order = joint.Fence(op["host"], root).units
                for unit in reversed(order):
                    index = events.index(("stop", unit))
                    self.assertEqual(events[index-1], ("check",))
                self.assertEqual([e[1] for e in events if e[0] == "stop"], order[::-1])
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
                    events.clear()
                    db.return_value.verify_started.side_effect = lambda: events.append(("verified",))
                    checks.clear()
                    step("start")
                    self.assertEqual(len(checks), 2 * len(units))
                    db.return_value.verify_started.assert_called_once()
                    expected = []
                    for unit in order:
                        expected.extend([("check",), ("reload",), ("check",), ("start", unit)])
                        if unit == joint.PG:
                            expected.append(("verified",))
                    self.assertEqual(events, expected)
                self.assertFalse(any(path.exists() for path in units.values()))

    def test_node_stop_checks_controller_watch(self):
        with tempfile.TemporaryDirectory() as tmp:
            ops = pair()
            root = Path(tmp)/joint.key(ops[0]["rollout"])
            root.mkdir()
            joint.freeze(root/"operations", ops)
            with (root/"dispatch").open("w") as stream, patch.object(joint, "STATE", Path(tmp)), \
                    patch.object(joint.socket, "gethostname", return_value="ultraviolet"), \
                    patch.object(joint, "systemctl", return_value=str(os.getpid())), \
                    patch.object(joint, "fleet_step", side_effect=ValueError("watch lost")) as step:
                joint.fcntl.flock(stream, joint.fcntl.LOCK_EX)
                json.dump([os.getpid(), "fence", ops[0]], stream)
                stream.flush()
                with self.assertRaisesRegex(ValueError, "watch lost"):
                    joint.attest("check", ops[0], True)
                self.assertEqual(step.call_args.args[:2], ("check", ops[1]))
                joint.attest("check", ops[1], True)
                with self.assertRaisesRegex(ValueError, "stale dispatch"):
                    joint.attest("fence", ops[1], True)

    def test_additional_selected_service(self):
        watch, controller = pair()
        other = dict(watch, host="gnomon", id="other-node")
        ops = [watch, other, controller]
        with self.assertRaises(ValueError):
            joint.plan_for(ops)
        controller["after"].append(dict(host=other["host"], operation=other["id"]))
        with tempfile.TemporaryDirectory() as tmp:
            executor = joint.Executor(Path(tmp), ops, Mock())
            nodes = joint.coordinated.probe["canaries"](executor.plan)
            self.assertEqual(nodes, ["vermissian", "gnomon"])
            with patch.object(joint.subprocess, "run") as dispatch:
                executor.each("reserve")
                self.assertEqual([json.loads(c.kwargs["input"]) for c in dispatch.call_args_list], ops)
        other["rollout"] = "different"
        with self.assertRaises(ValueError):
            joint.plan_for(ops)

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

"""Disposable paired-controller probe with typed command and retrieval controls."""
from contextlib import nullcontext
import json
from pathlib import Path
import runpy
import tempfile
import time
import unittest
from unittest.mock import Mock, patch

import coordinated
from coordinated import JointLook, check, claim, PASS


class PairTest(unittest.TestCase):
    def test_standing_executor(self):
        pg = runpy.run_path(str(Path(__file__).resolve().parents[3] / "internal/store/postgres/cutover.py"))
        for failure in ("wrong database", "after enable", ""):
            with self.subTest(failure=failure), tempfile.TemporaryDirectory() as temp:
                directory = Path(temp)
                executor, operation = Mock(), Mock()
                executor.reserve.return_value = nullcontext(operation)
                operation.source_store = {"system": "old"}
                operation.enable.side_effect = lambda: self.assertTrue((directory / "writes-possible").exists())
                target = {"system": "new"}
                def prepare(*args):
                    operation.fence_and_stop.assert_called_once_with()
                    return Mock()

                pg["prepare"] = Mock(side_effect=prepare)
                pg["verify_endpoint"] = Mock(return_value=target)
                if failure == "wrong database":
                    pg["verify_endpoint"].side_effect = ValueError(failure)
                with patch.object(coordinated.runpy, "run_path", return_value=pg), patch.object(coordinated, "check") as checks:
                    if failure == "after enable":
                        checks.side_effect = [None, ValueError(failure)]

                    deadline = time.time() + 5
                    def run():
                        coordinated.coordinate(executor, {"store": "/unused"}, directory, deadline)

                    if failure:
                        with self.assertRaisesRegex(ValueError, failure):
                            run()
                    else:
                        run()
                        operation.follow_originals.assert_called_once_with(directory / "joint", target)
                    pg["prepare"].assert_called_once()
                    self.assertEqual(pg["verify_endpoint"].call_args.kwargs.get("deadline"), deadline)
                    operation.recheck_watch_and_permits.assert_called_once()
                    self.assertEqual(operation.handback_if_fenced.called, failure == "wrong database")
                    self.assertEqual(operation.enable.called, failure != "wrong database")

    def test_old_snapshot_cannot_authorize_switch(self):
        plan = dict(operation="op", controller="control", canary="node", hosts={"node": {}, "control": {}})
        with tempfile.TemporaryDirectory() as root:
            deadline = time.time() + 5
            record = coordinated.probe["Record"](root, dict(plan, coordinated=True), "node")
            with record.lock:
                attempt = record.begin("snapshot", "op", deadline, {}, store={})
                attempt.update(verdict=PASS, claims=[claim("registration node", PASS)])
                record.save()
            with self.assertRaisesRegex(ValueError, "registration control"):
                check(root, plan, "snapshot", {}, deadline)

    def test_receipts(self):
        plan = dict(operation="op", controller="control", canary="node", hosts={
            h: dict(revision="new", package="/package") for h in ("node", "control")})
        source, target = {"system": "one"}, {"system": "two"}
        receipts, reads = {}, []

        def cli(look, *args, **kwargs):
            ident = args[args.index("--id") + 1]
            if "--async" in args:
                receipts[ident] = dict(operationId=ident, execution="run-" + ident, host="node",
                                       phase="passed", exitCode=0, output=f"fp\nnode\n/tmp\n{ident}\n")
            else:
                reads.append(ident)
            return json.dumps(receipts[ident])

        def processes(look, host, replaced=True):
            return [claim(host, PASS, identity=dict(pid=1, start=2))]

        def sql(look, query):
            if case == "transient store" and look.phase == "controller" and not look.attempt["looks"]:
                raise coordinated.probe["Unseen"]("starting")
            return serving

        def fact(look):
            if case == "transient continuity" and look.phase == "controller" and not look.attempt["looks"]:
                raise OSError("reconnecting")
            return claim("continuity", PASS)

        def hosts(look):
            rows = {h: dict(heard=100, build="new", protocol=protocol) for h in plan["hosts"]}
            if protocol == 8:
                samples.append(look.attempt["looks"])
                if case == "alternating":
                    del rows["node" if len(samples) % 2 else "control"]
                if case == "missing controller":
                    del rows["control"]
                elif case == "stale controller":
                    rows["control"]["heard"] = 1
                elif case == "old controller":
                    rows["control"]["build"] = "old"
                elif case == "controller protocol":
                    rows["control"]["protocol"] = 7
            return 100, rows

        with patch.multiple(JointLook, cli=cli, hosts=hosts, processes=processes, releases=fact, sessions=fact,
                            executions=fact, on=lambda *a: "node", sql=sql,
                            package=lambda _, h: claim(h, PASS),
                            workspace=lambda _: dict(path="/tmp", fingerprint="fp\n")):
            for case in ("wrong protocol", "lost receipt", "healthy", "missing controller",
                         "stale controller", "old controller", "controller protocol", "alternating",
                         "transient store", "transient continuity"):
                with self.subTest(case=case), tempfile.TemporaryDirectory() as root:
                    samples = []
                    receipts.clear()
                    reads.clear()
                    deadline = time.time() + 5
                    serving, protocol = source, 7
                    with self.assertRaises(ValueError):
                        check(root, plan, "controller", target, deadline)
                    check(root, plan, "snapshot", source, deadline)
                    original, = receipts
                    self.assertEqual(reads, [original])
                    reads.clear()
                    serving, protocol = target, 8
                    if case == "wrong protocol":
                        protocol = 7
                    if case == "lost receipt":
                        receipts[original]["output"] = "changed"
                    if case.startswith("transient"):
                        with patch.object(coordinated.time, "sleep") as sleep:
                            check(root, plan, "controller", target, deadline)
                            sleep.assert_called_once()
                        self.assertEqual(len(receipts), 2)
                    elif case == "healthy":
                        check(root, plan, "controller", target, deadline)
                        self.assertEqual(len(receipts), 2)
                        self.assertCountEqual(reads, receipts.keys())
                        check(root, plan, "follow", target, deadline)
                    else:
                        with patch.object(coordinated, "time", wraps=time) as clock, self.assertRaises(ValueError):
                            clock.time.return_value = deadline - 0.5
                            clock.sleep.side_effect = lambda _: setattr(clock.time, "return_value", deadline)
                            check(root, plan, "controller", target, deadline)
                        if case in ("old controller", "stale controller", "missing controller", "alternating"):
                            clock.sleep.assert_called_once()
                            self.assertLessEqual(clock.sleep.call_args.args[0], 0.5)
                        else:
                            clock.sleep.assert_not_called()


if __name__ == "__main__":
    unittest.main()

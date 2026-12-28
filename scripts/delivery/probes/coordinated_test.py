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
                pg["prepare"] = Mock()
                pg["verify_endpoint"] = Mock(return_value=target)
                if failure == "wrong database":
                    pg["verify_endpoint"].side_effect = ValueError(failure)
                with patch.object(coordinated.runpy, "run_path", return_value=pg), patch.object(coordinated, "check") as checks:
                    if failure == "after enable":
                        checks.side_effect = [None, ValueError(failure)]

                    def run():
                        coordinated.coordinate(executor, {"store": "/unused"}, directory, time.time() + 5)

                    if failure:
                        with self.assertRaisesRegex(ValueError, failure):
                            run()
                    else:
                        run()
                        operation.follow_originals.assert_called_once_with(directory / "joint", target)
                    operation.recheck_watch_and_permits.assert_called_once()
                    self.assertEqual(operation.handback_if_fenced.called, failure == "wrong database")
                    self.assertEqual(operation.enable.called, failure != "wrong database")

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

        def fact(look):
            return claim("continuity", PASS)

        def hosts(look):
            return 1, {"node": dict(heard=1, build="new", protocol=protocol)}

        with patch.multiple(JointLook, cli=cli, hosts=hosts, processes=processes, releases=fact, sessions=fact,
                            executions=fact, on=lambda *a: "node", sql=lambda *a: serving,
                            package=lambda _, h: claim(h, PASS),
                            workspace=lambda _: dict(path="/tmp", fingerprint="fp\n")):
            for case in ("wrong protocol", "lost receipt", "healthy"):
                with self.subTest(case=case), tempfile.TemporaryDirectory() as root:
                    receipts.clear()
                    reads.clear()
                    deadline = time.time() + 5
                    serving, protocol = source, 7
                    with self.assertRaises(ValueError):
                        check(root, plan, "controller", target, deadline)
                    check(root, plan, "snapshot", source, deadline)
                    original, = receipts
                    serving, protocol = target, 8
                    if case == "wrong protocol":
                        protocol = 7
                    if case == "lost receipt":
                        receipts[original]["output"] = "changed"
                    if case == "healthy":
                        check(root, plan, "controller", target, deadline)
                        self.assertEqual(len(receipts), 2)
                        self.assertEqual(reads, [original, *receipts])
                        check(root, plan, "follow", target, deadline)
                    else:
                        with self.assertRaises(ValueError):
                            check(root, plan, "controller", target, deadline)


if __name__ == "__main__":
    unittest.main()

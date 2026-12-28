"""Run with python3 scripts/delivery/probes/receipt_test.py."""
from pathlib import Path
import json
import runpy
import unittest
from unittest.mock import Mock

Look = runpy.run_path(str(Path(__file__).with_name("orrery-probe")))["Look"]


class ReceiptTest(unittest.TestCase):
    def test_original_and_retrieved(self):
        look = Look.__new__(Look)
        look.canary = "node"
        look.plan = {"operation": "roll"}
        look.phase = "controller"
        look.attempt = {"name": "window"}
        look.record = {"id": "record", "phases": {"controller": [look.attempt]}}
        look.save = Mock()
        look.workspace = Mock(return_value={"path": "/tmp", "fingerprint": "fp\n"})
        look.on = Mock(return_value="node")
        result = dict(operationId="roll-record-controller-window-1", execution="run-1", host="node",
                      phase="passed", exitCode=0, output="fp\nnode\n/tmp\nnonce\n")
        look.cli = Mock(return_value=json.dumps(result))
        self.assertEqual(look.remote([])["outcome"], "pass")
        self.assertEqual(look.receipts()[0]["outcome"], "pass")
        for key, value in dict(operationId="other", exitCode=1, truncated=True, execution="other",
                               output="different nonce").items():
            with self.subTest(key=key):
                look.cli.return_value = json.dumps(result | {key: value})
                self.assertEqual(look.remote([])["outcome"], "fail")
                self.assertEqual(look.receipts()[0]["outcome"], "fail")
        self.assertEqual(look.attempt["commands"][0]["receipt"], result)


if __name__ == "__main__":
    unittest.main()

import sqlite3
import unittest

from review_report import report


class ReportTest(unittest.TestCase):
    def test_reopen_and_incomplete_usage(self):
        db = sqlite3.connect(":memory:")
        db.executescript("""
            CREATE TABLE requests(id, completed_at, input_tokens);
            INSERT INTO requests(id,completed_at) VALUES (1,50),(2,60),(3,NULL);
            CREATE TABLE llm_trace(step_id, request_id, input_tokens, output_tokens,
                    cache_read_tokens, cache_write_tokens, usage_state);
            INSERT INTO llm_trace VALUES ('lead',1,3,2,4,1,'complete'),
                ('fix',2,5,5,0,0,'complete'), ('fix',3,500,500,0,0,'complete');
        """)
        design = {
            "candidates": [{"submission": {"id": "a"}, "revision": "rev"}],
            "reviews": [
                {"candidate": "a", "carried": {"old": "x"}, "sealed": 10},
                {"candidate": "b", "stage": "closure", "prior": ["a"],
                 "started": 20, "sealed": 60, "execution": "lead", "assignments": ["lead"],
                 "blockers": ["old", "bug"], "delta": {"groups": [
                     {"primary": [{"path": "app"}], "primaryTokens": "200"}]}},
            ],
            "invocations": [
                {"id": "fix", "role": "Engineer", "cause": "correction", "base": "rev"},
                {"id": "lead", "state": "ended", "reviewTask": {"sealed": 55, "verdicts": [
                    {"finding": "old", "result": "remaining"}, {"finding": "bug", "result": "fixed"}]}}
            ],
        }
        row = report(design, db)[-1]
        self.assertEqual((row["fixed"], row["remaining"], row["regressed"]), (1, 1, ["old"]))
        self.assertEqual((row["files"], row["primaryTokens"]), (1, 200))
        self.assertEqual((row["msPerFix"], row["tokensPerFix"]), (50, 20))
        self.assertIsNone(row["afterDelivery"])
        design["delivered"] = {"releases": ["b"]}
        design["history"] = [{"cause": "fulfill"}, {"operationId": "escape-x"}, {"operationId": "report"}]
        subject = {"kind": "SUBJECT_KIND_RELEASE", "id": "b"}
        design["observations"] = [{"id": id, "evidence": {"subject": subject}}
                                  for id in ["escape-before", "escape-x", "report"]]
        self.assertEqual(report(design, db)[-1]["afterDelivery"], ["escape-x"])
        db.execute("UPDATE llm_trace SET usage_state='partial' WHERE request_id=1")
        self.assertIsNone(report(design, db)[-1]["tokensPerFix"])
        design["reviews"][1].pop("sealed")
        row = report(design, db)[-1]
        self.assertIsNone(row["fixed"])
        self.assertIsNone(row["msPerFix"])

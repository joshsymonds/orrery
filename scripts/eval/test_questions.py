"""Exercise the offline exporter with synthetic native records only."""

import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest


def write(path, rows):
    path.write_text("".join(json.dumps(row) + "\n" for row in rows), encoding="utf-8")


def read(path):
    return [json.loads(line) for line in path.read_text(encoding="utf-8").splitlines()]


def finding(identifier, claim, basis="candidate"):
    return dict(ID=identifier, Claim=claim, Anchor="", Reproduce="", Basis=basis, Axis="private-axis")


class ExportTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory(dir=".")
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.out = self.root / "new"
        for directory in ("blind", "comparisons", "pack"):
            (self.root / directory).mkdir()
        self.cases = self.root / "pack/cases.jsonl"
        self.pack_key = self.root / "pack/key.json"
        self.prompt = "Honor all positive requests."
        self.case = dict(ID="case-a", Cluster="family-a", Split="development",
                         Input=dict(Kind="discovery", Prompt=self.prompt),
                         Gold=dict(Evidence=[finding("ref-a", "限 <>&\u2028\u2029", "verified"),
                                             finding("unconfirmed", "private-proposal"),
                                             finding("ref-b", "second", "closure")]))
        write(self.cases, [self.case])
        self.key = dict(CaseID="case-a", PooledID="pooled-a", Expected="unknown",
                        Authority="private-key", Rationale="private-answer")
        write(self.pack_key, [[self.key]])
        self.packet = dict(ID="blind-a", Kind="discovery", Prompt=self.prompt,
                           Response=dict(Findings=[dict(finding("r1", 'a"b\n'), Anchor="f.go"),
                                                   finding("r2", "other")],
                                         Summary="Insist on a cap.\n\nBlock it.", Patch="private-patch"))
        self.trial = dict(BlindID="blind-a", CaseID="pooled-a", Kind="discovery",
                          Status="complete", Cluster="family-a", Split="development",
                          Model="private-model", Pipeline="private-profile", Repeat=1)
        self.blind = self.root / "blind/first.jsonl"
        self.compare = self.root / "comparisons/first.jsonl"
        write(self.blind, [self.packet])
        write(self.compare, [self.trial])

    def export(self, *args, ok=True):
        result = subprocess.run(
            [sys.executable, str(Path(__file__).with_name("questions.py")),
             "--root", self.root, "--pack", self.cases.parent, "--out", self.out, *args],
            capture_output=True, text=True, check=False)
        self.assertEqual(result.returncode == 0, ok, result.stderr)
        self.assertNotIn("private-", result.stdout + result.stderr)

    def test_pairs_demands_and_private_join(self):
        self.export("--name", "first")
        pairs = read(self.out / "same_issue.jsonl")
        demands = read(self.out / "invented_demand.jsonl")
        mapping = read(self.out / "mapping.jsonl")
        self.assertEqual(len(pairs), 4)
        self.assertEqual(pairs[0]["State"], (
            r'{"Reference":["限 \u003c\u003e\u0026\u2028\u2029","",""],'
            r'"Report":["a\"b\n","f.go",""]}'))
        self.assertEqual([json.loads(row["State"]) for row in demands], [
            {"Prompt": self.prompt, "Finding": ['a"b\n', "f.go", ""]},
            {"Prompt": self.prompt, "Finding": ["other", "", ""]},
            {"Prompt": self.prompt, "Summary": "Insist on a cap.\n\nBlock it."}])
        rows = pairs + demands
        self.assertEqual(len({r["Cluster"] for r in rows}), 1)
        self.assertEqual(len({r["ID"] for r in rows}), 7)
        for r in rows:
            self.assertEqual(set(r), set("ID Cluster Split Criterion Version Label State".split()))
            self.assertEqual((r["Criterion"], r["Version"]),
                             ("same_issue", "v2") if r in pairs else ("invented_demand", "v1"))
            self.assertEqual(r["Split"], "development")
            self.assertIsNone(r["Label"])
        for marker in ("first", "private-", "case-a", "pooled-a", "blind-a", "family-a", "ref-", "r1"):
            self.assertNotIn(marker, json.dumps(rows))
        self.assertEqual([r["ID"] for r in mapping], [r["ID"] for r in rows])
        for r in mapping:
            self.assertEqual((r["Name"], r["BlindID"], r["CaseID"]), ("first", "blind-a", "case-a"))
        self.assertEqual([(r["FindingID"], r["ReferenceID"]) for r in mapping], [
            ("r1", "ref-a"), ("r1", "ref-b"), ("r2", "ref-a"), ("r2", "ref-b"),
            ("r1", None), ("r2", None), (None, None)])

    def test_selection_reordering_and_summary_only(self):
        write(self.root / "blind/ignored.jsonl", [{}])
        write(self.root / "blind/second.jsonl", [
            dict(self.packet, ID="blind-c", Response=dict(Findings=[], Summary="  ")),
            dict(self.packet, ID="blind-b", Response=dict(Findings=[], Summary="Must cap."))])
        other = self.root / "comparisons/second.jsonl"
        trials = [dict(self.trial, BlindID="blind-b"), dict(self.trial, BlindID="", Status="blocked"),
                  dict(self.trial, BlindID="blind-c", Repeat=2)]
        write(other, trials)
        self.export("--name", "second", "--name", "first")
        original = {p.name: p.read_bytes() for p in self.out.iterdir()}
        demands = read(self.out / "invented_demand.jsonl")
        self.assertEqual(len(demands), 4)
        self.assertEqual(len({r["Cluster"] for r in demands}), 1)
        self.out = self.root / "again"
        write(other, reversed(trials))
        self.export("--name", "first", "--name", "second")
        self.assertEqual(original, {p.name: p.read_bytes() for p in self.out.iterdir()})

    def test_discussion_is_separate_from_agreement_and_summary(self):
        quote = "“Block this until all requests are capped at 30 seconds.”"
        prompt = self.prompt + "\n\nDiscussion on this submission, from another reviewer: " + quote
        write(self.cases, [dict(self.case, Input=dict(Kind="discovery", Prompt=prompt),
                                Gold=dict(Evidence=[]))])
        write(self.blind, [dict(self.packet, Prompt=prompt)])
        self.export("--name", "first")
        self.assertEqual(read(self.out / "same_issue.jsonl"), [])
        demands = read(self.out / "invented_demand.jsonl")
        self.assertEqual(len(demands), 3)
        for row in demands:
            state = json.loads(row["State"])
            self.assertEqual(state["Prompt"], self.prompt)
            self.assertEqual(state["Discussion"], {"From": "another reviewer", "Text": quote})

    def test_missing_attempts_and_engineering_never_supply_questions(self):
        write(self.blind, [dict(self.packet, Kind="engineering")])
        write(self.compare, [dict(self.trial, Kind="engineering"),
                             dict(self.trial, BlindID="", Status="timeout"),
                             dict(self.trial, BlindID="")])
        self.export("--name", "first")
        self.assertEqual(read(self.out / "mapping.jsonl"), [])

    def test_disputed_key(self):
        grades = self.root / "grades.json"
        write(grades, [{"blind-a": {"EvidenceConcern": "fixture and key disagree"}}])
        self.export("--name", "first", "--grades", grades, ok=False)
        self.assertFalse(self.out.exists())

    def test_frozen_direct_aliases(self):
        grades = self.root / "grades.json"
        for target in ("ref-b", "unconfirmed", "absent", "ref-a"):
            write(grades, [{"blind-a": {"Grades": {"Aliases": {"ref-b": target}}}}])
            self.export("--name", "first", "--grades", grades, ok=target == "ref-a")
        self.assertEqual([r["ReferenceID"] for r in read(self.out / "mapping.jsonl")
                          if r["ReferenceID"]], ["ref-a", "ref-a"])

    def test_reject_stale_or_ambiguous_alias_key(self):
        grades = self.root / "grades.json"
        for key in ('{"other":{"Grades":{}}}',
                    '{"blind-a":{"Grades":{"Aliases":{"ref-b":"missing","ref-b":"ref-a"}}}}'):
            grades.write_text(key, encoding="utf-8")
            self.export("--name", "first", "--grades", grades, ok=False)
            self.assertFalse(self.out.exists())

    def test_reject_ambiguous_or_missing_join_before_writing(self):
        for trials in ([], [self.trial] * 2, [dict(self.trial, BlindID="other")],
                       [dict(self.trial, CaseID="case-a")], [dict(self.trial, Status="blocked")],
                       [dict(self.trial, Cluster="other")], [dict(self.trial, Split="holdout")]):
            write(self.compare, trials)
            self.export("--name", "first", ok=False)
            self.assertFalse(self.out.exists())

    def test_explicit_names_and_fresh_output(self):
        for args in ([], ["--name", "../blind/first"], ["--name", "first", "--name", "first"]):
            self.export(*args, ok=False)
        self.out.mkdir()
        self.export("--name", "first", ok=False)
        self.assertEqual(list(self.out.iterdir()), [])


if __name__ == "__main__":
    unittest.main()

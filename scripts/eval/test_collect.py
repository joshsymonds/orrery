"""Synthetic one-step records with real offline Vada planning and exports."""

import copy
import hashlib
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest


def write(path, value):
    path.write_text(json.dumps(value) + "\n")


def read(path):
    return json.loads(path.read_bytes())


def finding(name, basis="candidate"):
    return dict(
        ID="source-" + name, Axis="rigidity", Claim=name, Anchor="app.go", Reproduce="try 45", Basis=basis
    )


class CollectTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        base = Path(tmp.name)
        self.root, self.pack, self.batch = base / "queue", base / "pack", base / "batch"
        self.study, self.grades = base / "study.json", base / "grades.json"
        self.mapping = self.batch / "mapping.json"
        self.blind = self.batch / "blind.json"
        self.decisions = self.batch / "decisions.json"
        for folder in ("runs", "configs", "blind", "comparisons"):
            (self.root / folder).mkdir(parents=True)
        self.pack.mkdir()
        self.cases, self.key = self.pack / "cases.jsonl", self.pack / "key.json"
        evidence = [finding("first", "verified"), finding("second", "closure"), finding("proposal")]
        inputs = dict(
            Kind="discovery",
            Repo="sample",
            Revision="a" * 40,
            Prompt="Honor requests.",
            Specialists={"controls": "check guards", "performance": "check cost"},
        )
        history = [dict(ID="missing", Status="missing", Model="none", StartMS=1, EndMS=1)]
        self.case = dict(
            ID="case-a",
            Split="development",
            Cluster="group-a",
            Input=inputs,
            Gold=dict(Evidence=evidence, Runs=history),
        )
        write(self.cases, self.case)
        subject = "\0".join(["sample", inputs["Revision"], "group-a"])
        pooled = "candidate-" + hashlib.sha256(subject.encode()).hexdigest()
        write(self.key, [dict(CaseID="case-a", PooledID=pooled, Clean=True, Axis="rigidity")])
        self.order = self.root / "ordered.list"
        self.order.write_text("one\ntwo\nthree\n")
        self.cell("one", "controls", [finding("third"), finding("fourth")], "check", 0.25)
        self.cell("two", "performance", [], "", None)
        self.cell("three", "controls", [finding("fifth")], "note", 0, agent="eval-b")
        self.record = self.root / "runs/one/000001/result.json"
        self.config = self.root / "configs/one.json"
        self.export = self.root / "blind/one.jsonl"
        self.args = [
            "--root",
            self.root,
            "--pack",
            self.pack,
            "--case",
            "case-a",
            "--split",
            "development",
            "--grades",
            self.grades,
            "--batch",
            self.batch,
        ]

    def cell(self, name, axis, reports, summary, cost, agent="eval-a", case_id="case-a", **config):
        cfg = self.root / "configs" / (name + ".json")
        run = self.root / "runs" / name
        trial = run / "000001"
        run.mkdir(mode=0o700)
        trial.mkdir(mode=0o700)
        variant = dict(Model="example-model", Harness="example", Effort="high", Pipeline="specialist-" + axis)
        settings = dict(
            Host="example-host",
            Repos={"sample": str(self.pack / "source.git")},
            Corpus=[str(self.cases)],
            Variants=[dict(variant, Agent=agent)],
            CaseIDs=[case_id],
            Split="development",
            Repeats=1,
            Parallel=1,
            TimeoutSeconds=30,
            MaxSteps=1,
        )
        write(cfg, {**settings, **config})
        cmd = ["vada", "eval"]
        flags = ["--config", cfg]
        fingerprint = subprocess.check_output([*cmd, "plan", *flags], text=True).split()[-1]
        write(run / "manifest.json", fingerprint + "/" + "b" * 64)
        answer = dict(Summary=summary, Findings=reports, Patch="")
        worker = dict(
            Status="complete",
            End="done",
            Uncertain=False,
            ResolvedModel="example-model",
            Axes=[axis],
            Response=answer,
            RoutedUSD=cost,
        )
        result = dict(
            variant,
            CaseID=case_id,
            Cluster="group-a",
            Kind="discovery",
            Split="development",
            Status="complete",
            Route="example-host/" + agent,
            Repeat=1,
            WallMS=12,
            RoutedUSD=cost,
        )
        rows = [dict(f, ID=f"r{i}") for i, f in enumerate(reports, 1)]
        record = dict(
            Trial=result, Workers=[worker], Response=dict(answer, Summary="", Findings=rows or None)
        )
        self.seal(trial, record)
        self.export_cell(name)

    def export_cell(self, name):
        cmd = ["vada", "eval"]
        flags = ["--config", self.root / "configs" / (name + ".json")]
        run = self.root / "runs" / name
        for verb, option, folder in (
            ("blind", "--summaries", "blind"),
            ("compare", "--jsonl", "comparisons"),
        ):
            data = subprocess.check_output([*cmd, verb, *flags, "--dir", run, option])
            (self.root / folder / (name + ".jsonl")).write_bytes(data)
        grades = read(self.grades) if self.grades.exists() else {}
        grades[json.loads(data)["BlindID"]] = {}
        write(self.grades, grades)

    def seal(self, trial, record):
        write(trial / "worker-1.json", record["Workers"][0])
        path = trial / "result.json"
        write(path, record)
        fingerprint = read(trial.parent / "manifest.json").split("/")[0]
        digest = hashlib.sha256(f"{fingerprint}/0/".encode() + path.read_bytes())
        write(trial / "seal.json", digest.hexdigest())

    def invoke(self, mode="prepare", fail=False):
        args = [sys.executable, Path(__file__).with_name("collect.py"), mode, *self.args]
        if mode == "merge":
            args.extend(["--decisions", self.decisions, "--out", self.study])
        result = subprocess.run(args, capture_output=True, text=True, timeout=15)
        self.assertNotIn("Traceback", result.stderr)
        self.assertEqual(result.returncode != 0, fail, result.stderr)
        if fail and mode == "merge":
            self.assertFalse(self.study.exists())

    def adjudicate(self):
        self.invoke()
        data = read(self.decisions)
        data["Clean"] = "no"
        data["Issues"] = [
            dict(ID=i, Axis="parsimony", Material="yes", Evidence="probe " + i) for i in ("old", "new")
        ]
        for row in read(self.blind)["Reports"]:
            issue = {"first": "old", "third": "old", "fourth": "new"}.get(row["Claim"], "")
            data["Reports"][row["ID"]].update(
                Supported="yes" if issue else "unknown",
                Issue=issue,
                Material="yes",
                Actionable="no",
                Demand="unknown",
                Evidence="check " + row["Claim"],
            )
        for summary in data["Summaries"].values():
            summary.update(Demand="no", Evidence="no obligation")
        write(self.decisions, data)
        return data

    def test_blind_and_merge(self):
        data = self.adjudicate()
        blind = read(self.blind)
        self.assertEqual(set(blind), {"Prompt", "Reports", "Summaries"})
        self.assertEqual(blind["Prompt"], "Honor requests.")
        for row in blind["Reports"]:
            self.assertEqual(set(row), {"ID", "Claim", "Anchor", "Reproduce"})
            self.assertEqual(data["Reports"][row["ID"]]["DuplicateOf"], "")
        self.assertCountEqual(
            [r["Claim"] for r in blind["Reports"]], ["first", "second", "third", "fourth", "fifth"]
        )
        self.assertCountEqual([r["Summary"] for r in blind["Summaries"]], ["check", "", "note"])
        for row in blind["Summaries"]:
            self.assertEqual(set(row), {"ID", "Summary"})
        ids = [r["ID"] for r in blind["Reports"] + blind["Summaries"]]
        self.assertEqual(len(set(ids)), 8)
        for key in ids:
            self.assertRegex(key, "^[0-9a-f]{24}$")
        self.assertEqual(self.mapping.stat().st_mode & 0o077, 0)
        self.invoke("merge")
        study = read(self.study)
        self.assertEqual(set(study), {"Issues", "Reviews", "Clean"})
        self.assertEqual(study["Clean"], "no")
        self.assertEqual(study["Issues"], [dict(i, Historical=i["ID"] == "old") for i in data["Issues"]])
        one, two, three = study["Reviews"]
        self.assertEqual(one["Profile"], two["Profile"])
        self.assertNotEqual(one["Profile"], three["Profile"])
        self.assertNotIn("example", json.dumps(study))
        self.assertEqual([r["RoutedUSD"] for r in study["Reviews"]], [0.25, None, 0])
        self.assertEqual([r["Axis"] for r in study["Reviews"]], ["controls", "performance", "controls"])
        self.assertEqual(two["Findings"], [])
        self.assertEqual(two["SummaryDemand"], "no")
        self.assertEqual(two["SummaryEvidence"], "no obligation")
        for review in study["Reviews"]:
            self.assertIs(type(review["WallMS"]), int)
            self.assertEqual(review["WallMS"], 12)
        self.assertEqual([r["Issue"] for r in one["Findings"]], ["old", "new"])
        self.assertEqual(three["Findings"][0]["Supported"], "unknown")
        self.assertEqual(len(read(self.mapping)["Reviews"]), 3)
        self.args[-1] = self.batch.with_name("again")
        self.invoke()
        fresh = read(self.args[-1] / "blind.json")
        self.assertTrue(set(ids).isdisjoint(r["ID"] for r in fresh["Reports"] + fresh["Summaries"]))
        self.invoke(fail=True)
        old = self.study.read_bytes()
        self.args[-1] = self.batch
        self.study = self.study.with_name("other.json")
        self.invoke("merge")
        self.assertEqual(old, self.study.read_bytes())

    def test_refuse_unverified_queue_without_repair(self):
        for path in [
            self.export,
            self.root / "comparisons/two.jsonl",
            self.record,
            self.record.with_name("seal.json"),
            self.record.with_name("worker-1.json"),
            self.record.parents[1] / "manifest.json",
        ]:
            with self.subTest(path=path):
                original = path.read_bytes()
                path.unlink()
                self.invoke(fail=True)
                self.assertFalse(path.exists())
                path.write_bytes(original + (b" " if path in [self.export, self.record] else b"x"))
                self.invoke(fail=True)
                path.write_bytes(original)
        self.order.write_text(self.order.read_text() + "pending\n")
        (self.root / "configs/pending.json").write_bytes(self.config.read_bytes())
        self.invoke(fail=True)
        self.assertFalse((self.root / "runs/pending").exists())

    def test_wrong_source_or_concern(self):
        grades = read(self.grades)
        blind = next(iter(grades))
        config = read(self.config)
        evidence = self.case["Gold"]["Evidence"]
        for path, value in [
            (self.grades, {}),
            (self.grades, {**grades, blind: {"EvidenceConcern": "recheck"}}),
            (self.key, [dict(read(self.key)[0], PooledID="other")]),
            (self.key, read(self.key) * 2),
            (self.config, dict(config, TimeoutSeconds=31)),
            (self.cases, dict(self.case, Gold=dict(self.case["Gold"], Evidence=evidence * 2))),
        ]:
            with self.subTest(path=path):
                original = path.read_bytes()
                write(path, value)
                self.invoke(fail=True)
                path.write_bytes(original)
        self.args[self.args.index("development")] = "holdout"
        self.invoke(fail=True)

    def test_unknown_grade_field_cannot_hide_hold(self):
        grades = read(self.grades)
        grades[next(iter(grades))]["evidenceConcern"] = "hold"
        write(self.grades, grades)
        self.invoke(fail=True)

    def test_does_not_write_under_inputs(self):
        self.args[-1] = self.root / "runs" / "new"
        self.invoke(fail=True)
        self.assertFalse(self.args[-1].exists())

    def test_even_resealed_mismatches_fail(self):
        original = read(self.record)
        for section, changes in [
            ("Trial", dict(Repeat=2)),
            ("Trial", dict(Route="other")),
            ("Trial", dict(Status="blocked")),
            ("Trial", dict(Pipeline="one")),
            ("Trial", dict(CaseID="case-b")),
            ("Worker", dict(Axes=["performance"])),
            ("Worker", dict(Uncertain=True)),
            ("Worker", dict(Response=dict(Summary="", Findings=[]))),
        ]:
            with self.subTest(changes=changes):
                changed = copy.deepcopy(original)
                target = changed["Workers"][0] if section == "Worker" else changed[section]
                target.update(changes)
                self.seal(self.record.parent, changed)
                self.invoke(fail=True)

    def test_compatible_exports_but_wrong_case(self):
        other = dict(
            self.case,
            ID="case-b",
            Input=dict(self.case["Input"], Revision="b" * 40),
            Gold=dict(self.case["Gold"], Runs=[dict(self.case["Gold"]["Runs"][0], ID="other")]),
        )
        with self.cases.open("a") as out:
            print(json.dumps(other), file=out)
        subject = "\0".join(["sample", "b" * 40, "group-a"])
        write(
            self.key,
            [
                *read(self.key),
                dict(CaseID="case-b", PooledID="candidate-" + hashlib.sha256(subject.encode()).hexdigest()),
            ],
        )
        self.fresh_queue()
        self.cell("one", "controls", [], "", None)
        self.cell("two", "performance", [], "", None, case_id="case-b")
        self.invoke(fail=True)

    def fresh_queue(self):
        self.root = self.root.with_name("new")
        self.args[1] = self.root
        for folder in ("runs", "configs", "blind", "comparisons"):
            (self.root / folder).mkdir(parents=True)
        (self.root / "ordered.list").write_text("one\ntwo\n")
        write(self.grades, {})

    def test_other_corpus_same_content(self):
        other = self.root / "copy.jsonl"
        other.write_bytes(self.cases.read_bytes())
        self.cell("extra", "controls", [], "", None, agent="eval-c", Corpus=[str(other)])
        self.order.write_text(self.order.read_text() + "extra\n")
        self.invoke(fail=True)

    def test_unequal_timeout(self):
        self.cell("extra", "controls", [], "", None, agent="eval-c", TimeoutSeconds=60)
        self.order.write_text(self.order.read_text() + "extra\n")
        self.invoke(fail=True)

    def test_invalid_evidence_with_valid_native_exports(self):
        self.fresh_queue()
        self.case["Gold"]["Evidence"][0]["Anchor"] = " "
        write(self.cases, self.case)
        self.cell("one", "controls", [], "", None)
        self.cell("two", "performance", [], "", None)
        self.invoke(fail=True)

    def test_zero_reports_still_requires_every_summary(self):
        self.fresh_queue()
        self.case["Gold"]["Evidence"] = []
        write(self.cases, self.case)
        self.cell("one", "controls", [], "  ", None)
        self.cell("two", "performance", [], "", None)
        self.invoke()
        data = read(self.decisions)
        self.assertEqual(data["Reports"], {})
        self.assertEqual(list(data["Summaries"].values()), [{"Demand": None, "Evidence": ""}] * 2)
        data["Clean"] = "unknown"
        write(self.decisions, data)
        self.invoke("merge", fail=True)
        for summary in data["Summaries"].values():
            summary["Demand"] = "unknown"
        first = read(self.mapping)["Reviews"][0]["ID"]
        data["Summaries"][first].update(Demand="yes", Evidence="claimed rule")
        write(self.decisions, data)
        self.invoke("merge", fail=True)
        data["Summaries"][first].update(Demand="unknown", Evidence="")
        write(self.decisions, data)
        self.invoke("merge")
        study = read(self.study)
        self.assertEqual(study["Clean"], "unknown")
        for review in study["Reviews"]:
            self.assertEqual(review["SummaryDemand"], "unknown")
            self.assertEqual(review["SummaryEvidence"], "")
            self.assertEqual(review["Findings"], [])

    def test_summary_decisions(self):
        data = self.adjudicate()
        one, two, three = [r["ID"] for r in read(self.mapping)["Reviews"]]
        demand = {"Demand": "yes", "Evidence": "requires a ceiling"}
        for key, value in [
            (one, "no"),
            (one, {"Demand": "yes", "Evidence": " "}),
            (one, {"Demand": "no", "Evidence": ""}),
            (one, {"Demand": "no"}),
            (one, {"Demand": "unknown", "Evidence": None}),
            (one, dict(demand, Other=True)),
            (two, demand),
        ]:
            with self.subTest(key=key, value=value):
                write(self.decisions, dict(data, Summaries={**data["Summaries"], key: value}))
                self.invoke("merge", fail=True)
        data["Summaries"][one] = demand
        data["Summaries"][three] = {"Demand": "unknown", "Evidence": "unclear"}
        write(self.decisions, data)
        self.invoke("merge")
        first, _, last = read(self.study)["Reviews"]
        self.assertEqual(first["SummaryDemand"], "yes")
        self.assertEqual(first["SummaryEvidence"], demand["Evidence"])
        self.assertEqual(last["SummaryEvidence"], "unclear")

    def reject_report_change(self, data, key, **change):
        with self.subTest(key=key, change=change):
            changed = copy.deepcopy(data)
            changed["Reports"][key].update(change)
            write(self.decisions, changed)
            self.invoke("merge", fail=True)

    def test_identical_reports_agree_across_reviews_and_history(self):
        self.fresh_queue()
        self.cell("one", "controls", [finding("first"), finding("fourth")], "", None)
        self.cell("two", "performance", [finding("first")], "", None)
        data = self.adjudicate()
        mapping = read(self.mapping)
        historical = next(k for k, v in mapping["Historical"].items() if v == "source-first")
        submitted = next(iter(mapping["Reviews"][1]["Findings"]))
        for key in (historical, submitted):
            self.reject_report_change(data, key, Issue="new")
            self.reject_report_change(data, key, Supported="no", Issue="")
            self.reject_report_change(data, key, Supported="unknown", Issue="")
        write(self.decisions, data)
        self.invoke("merge")

    def test_unsupported_duplicates(self):
        self.fresh_queue()
        original = finding("fifth")
        reports = [
            dict(original, ID="copy"),
            original,
            finding("paraphrase"),
            dict(original, ID="separate", Reproduce="try 46"),
            finding("third"),
            finding("unresolved"),
        ]
        self.cell("one", "controls", reports, "", None)
        self.cell("two", "performance", [original, finding("fourth")], "", None)
        data = self.adjudicate()
        mapping = read(self.mapping)
        first, second = mapping["Reviews"]
        duplicate, canonical, paraphrase, separate, supported, unresolved = first["Findings"]
        other = next(iter(second["Findings"]))
        history = next(k for k, v in mapping["Historical"].items() if v == "source-second")
        for key in (duplicate, canonical, paraphrase, separate, other, history):
            data["Reports"][key]["Supported"] = "no"
        data["Reports"][duplicate]["DuplicateOf"] = canonical
        data["Reports"][paraphrase]["DuplicateOf"] = canonical
        for target in ("", separate, paraphrase):
            self.reject_report_change(data, duplicate, DuplicateOf=target)
        for target in (other, history, paraphrase, "missing", supported, unresolved, None):
            self.reject_report_change(data, paraphrase, DuplicateOf=target)
        self.reject_report_change(data, canonical, DuplicateOf=duplicate)
        self.reject_report_change(data, supported, DuplicateOf=canonical)
        self.reject_report_change(data, history, DuplicateOf=canonical)
        self.reject_report_change(data, paraphrase, Supported="unknown")
        self.reject_report_change(data, paraphrase, Issue="old")
        write(self.decisions, data)
        self.invoke("merge")
        rows = read(self.study)["Reviews"][0]["Findings"]
        self.assertEqual([r["ID"] for r in rows], list(first["Findings"]))
        self.assertEqual([r["DuplicateOf"] for r in rows], [canonical, "", canonical, "", "", ""])

    def test_duplicate_worker_finding_ids(self):
        record = read(self.record)
        findings = record["Workers"][0]["Response"]["Findings"]
        findings[1]["ID"] = findings[0]["ID"]
        self.seal(self.record.parent, record)
        self.invoke(fail=True)

    def test_duplicate_profile_axis(self):
        self.cell("extra", "controls", [], "extra", None)
        self.order.write_text(self.order.read_text() + "extra\n")
        self.invoke(fail=True)

    def test_incomplete_or_invalid_decisions(self):
        data = self.adjudicate()
        report = next(k for k, v in data["Reports"].items() if v["Issue"] == "new")
        unknown = next(k for k, v in data["Reports"].items() if not v["Issue"])
        missing = copy.deepcopy(data)
        del missing["Reports"][report]["DuplicateOf"]
        write(self.decisions, missing)
        self.invoke("merge", fail=True)
        for changes in [
            dict(Clean=None),
            dict(Clean="yes"),
            dict(EvidenceConcern="hold"),
            dict(Reports={}),
            dict(Summaries={}),
            dict(Summaries=dict(data["Summaries"], extra="no")),
            dict(Issues=data["Issues"] * 2),
            dict(Issues=[]),
            dict(Issues=[*data["Issues"], dict(data["Issues"][0], ID="orphan")]),
            dict(Issues=[dict(i, Axis="generalist") for i in data["Issues"]]),
            dict(Issues=[dict(i, Evidence=" ") for i in data["Issues"]]),
            *[
                dict(Reports={**data["Reports"], report: dict(data["Reports"][report], **change)})
                for change in (
                    dict(Issue=""),
                    dict(Supported="no"),
                    dict(Demand=None),
                    dict(Material="no"),
                    dict(Evidence=" "),
                    dict(Actionable=True),
                )
            ],
            dict(Reports={**data["Reports"], unknown: dict(data["Reports"][unknown], Issue="old")}),
        ]:
            with self.subTest(changes=changes):
                write(self.decisions, dict(data, **changes))
                self.invoke("merge", fail=True)
        self.decisions.write_text('{"Clean":"no",' + json.dumps(data)[1:])
        self.invoke("merge", fail=True)

    def test_valid_new_seal_and_exports_do_not_rebind_decisions(self):
        self.adjudicate()
        record = read(self.record)
        record["Workers"][0]["Response"]["Summary"] = "edited"
        self.seal(self.record.parent, record)
        self.export_cell("one")
        self.invoke("merge", fail=True)

    def test_edited_after_blinding(self):
        self.adjudicate()
        for path in [
            self.mapping,
            self.blind,
            self.key,
            self.config,
            self.grades,
            self.order,
            self.record,
            self.export,
        ]:
            with self.subTest(path=path):
                original = path.read_bytes()
                path.write_bytes(original + b" ")
                self.invoke("merge", fail=True)
                path.write_bytes(original)


if __name__ == "__main__":
    unittest.main()

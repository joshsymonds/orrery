#!/usr/bin/env python3
"""Blind one completed specialist queue or merge its human decisions offline."""

import argparse
import fcntl
import hashlib
import math
import os
import secrets
import subprocess
from pathlib import Path

import questions
import queue_run


AXES = ("conformance", "rigidity", "controls", "performance", "parsimony")
PROFILE = ("Model", "Effort", "Route", "Harness")
ASSESSMENT = {"EvidenceConcern", "Grades", "Engineering", "JudgeUSD", "Model", "QuestionVersion"}


def read(path):
    if path.is_symlink() or not path.is_file():
        raise ValueError(f"expected regular file {path}")
    return questions.decode(path.read_bytes())


def encoded(value):
    return (questions.compact(value) + "\n").encode()


def write(path, value):
    data = encoded(value)
    with path.open("xb") as out:
        out.write(data)


def check_cell(root, name, case, pooled, pack):
    config = read(root / "configs" / (name + ".json"))
    (variant,) = config["Variants"]
    run = root / "runs" / name / "000001"
    record = read(run / "result.json")
    (worker,) = record["Workers"]
    trial = record["Trial"]
    packet = read(root / "blind" / (name + ".jsonl"))
    comparison = read(root / "comparisons" / (name + ".jsonl"))
    axis = variant["Pipeline"].removeprefix("specialist-")
    route = variant.get("Agent") or variant["Harness"] + "/" + variant["Model"]
    if (
        axis not in AXES
        or variant["Pipeline"] != "specialist-" + axis
        or config["Corpus"] != [str(pack / "cases.jsonl")]
        or config["CaseIDs"] != [case["ID"]]
        or config["Split"] != case["Split"]
        or config["Repeats"] != 1
        or trial["Repeat"] != 1
        or trial["Route"] != config["Host"] + "/" + route
        or trial["Kind"] != "discovery"
        or trial["CaseID"] != case["ID"]
        or trial["Cluster"] != case["Cluster"]
        or trial["Split"] != case["Split"]
        or worker["Axes"] != [axis]
        or worker != read(run / "worker-1.json")
    ):
        raise ValueError(f"{name}: expected one matching specialist and repeat")

    if (
        comparison["CaseID"] != pooled
        or comparison["Status"] != "complete"
        or any(
            comparison[k] != trial[k]
            for k in (*PROFILE, "Pipeline", "Kind", "Cluster", "Split", "Repeat", "WallMS", "RoutedUSD")
        )
        or not packet["ID"].strip()
        or packet["ID"] != comparison["BlindID"]
        or packet["Kind"] != "discovery"
        or packet["Prompt"] != case["Input"]["Prompt"]
    ):
        raise ValueError(f"{name}: unmatched answer or comparison")
    cost = trial["RoutedUSD"]
    if (
        worker["RoutedUSD"] != cost
        or type(trial["WallMS"]) is not int
        or trial["WallMS"] < 0
        or cost is not None
        and (type(cost) not in (float, int) or not math.isfinite(cost) or cost < 0)
    ):
        raise ValueError(f"{name}: invalid trial measurements")

    # Campaign combination replaces worker-local IDs and keeps summaries on workers.
    answer = worker["Response"]
    findings = answer["Findings"]
    if not isinstance(findings, list) or answer["Patch"] or not isinstance(answer["Summary"], str):
        raise ValueError(f"{name}: invalid Discovery response")
    questions.index(findings)
    rows = [dict(f, ID=f"r{i}") for i, f in enumerate(findings, 1)]
    if (
        any(f["Basis"] != "candidate" for f in rows)
        or record["Response"] != dict(Findings=rows or None, Summary="", Patch="")
        or packet["Response"] != dict(Findings=rows, Summary=answer["Summary"], Patch="")
    ):
        raise ValueError(f"{name}: answer does not match sealed worker")
    return config, trial, packet, axis


def verify_queue(args):
    root = args.root
    vada = [args.vada, "eval"]
    completed, _ = queue_run.plan(root, vada, require_complete=True)
    paths = [root / "ordered.list", args.pack / "cases.jsonl", args.pack / "key.json", args.grades]
    for name, flags in completed:
        queue_run.export(root, vada, name, flags, check_only=True)
        run = root / "runs" / name
        paths.extend(
            [
                root / "configs" / (name + ".json"),
                run / "manifest.json",
                *(run / "000001" / f for f in ("result.json", "seal.json", "worker-1.json")),
                *(root / d / (name + ".jsonl") for d in ("blind", "comparisons")),
            ]
        )
    # Bind even byte edits that preserve native JSON values. A new private seed
    # gives independent aliases and permutations for each preparation.
    digest = hashlib.sha256()
    for path in paths:
        digest.update(hashlib.sha256(path.read_bytes()).digest())
    return completed, digest.hexdigest()


def collect(args, seed):
    root, pack = args.root, args.pack
    cases = pack / "cases.jsonl"
    key = pack / "key.json"
    if cases.is_symlink() or not cases.is_file():
        raise ValueError("expected regular cases.jsonl")
    case = questions.index(questions.jsonl(cases))[args.case]
    labels = read(key)
    pooled = questions.index(labels, "CaseID")[case["ID"]]["PooledID"]
    questions.index(labels, "PooledID")
    if case["Input"]["Kind"] != "discovery" or case["Split"] != args.split:
        raise ValueError("expected Discovery on the selected split")
    grades = read(args.grades)
    completed, binding = verify_queue(args)

    def alias(*parts):
        return questions.opaque(seed, binding, *parts)

    reports, summaries, reviews, profiles = [], [], [], {}
    cells = set()
    settings = set()

    def report(source, finding):
        claim, anchor, reproduce = questions.excerpt(finding)
        if not claim.strip() or not anchor.strip() or finding["Axis"] not in AXES:
            raise ValueError("invalid evidence or finding")
        token = alias(source, finding["ID"])
        reports.append(dict(ID=token, Claim=claim, Anchor=anchor, Reproduce=reproduce))
        return token

    refs = questions.references(case["Gold"]["Evidence"], {})
    historical = {report("history", ref): k for k, ref in refs.items()}
    for name, _ in completed:
        config, trial, packet, axis = check_cell(root, name, case, pooled, pack)
        settings.add((config["Repos"][case["Input"]["Repo"]], config["TimeoutSeconds"]))
        blind = packet["ID"]
        grade = grades.pop(blind)
        if grade.keys() - ASSESSMENT:
            raise ValueError("unknown native assessment field")
        if grade.get("EvidenceConcern") is not None:
            raise ValueError("comparison held for evidence review")
        profile = {k: trial[k] for k in PROFILE}
        pid = alias("profile", profile)
        if (pid, axis) in cells:
            raise ValueError("duplicate profile and axis")
        cells.add((pid, axis))
        profiles[pid] = profile
        rid = alias("summary", blind)
        response = packet["Response"]
        summaries.append(dict(ID=rid, Summary=response["Summary"]))
        links = {report(blind, f): f["ID"] for f in response["Findings"]}
        reviews.append(
            dict(
                ID=rid,
                Name=name,
                BlindID=blind,
                Profile=pid,
                Axis=axis,
                WallMS=trial["WallMS"],
                RoutedUSD=trial["RoutedUSD"],
                Findings=links,
            )
        )
    if grades or len(settings) != 1:
        raise ValueError("unmatched grades or inconsistent repository or timeout")
    for rows in (reports, summaries):
        rows.sort(key=lambda row: row["ID"])
    questions.index(reports + summaries)
    mapping = dict(
        Seed=seed,
        Binding=binding,
        CaseID=case["ID"],
        Split=args.split,
        PooledID=pooled,
        Profiles=profiles,
        Reviews=reviews,
        Historical=historical,
    )
    return mapping, dict(Prompt=case["Input"]["Prompt"], Reports=reports, Summaries=summaries)


def template(blind):
    report = {
        "Issue": "",
        "DuplicateOf": "",
        "Supported": None,
        "Material": None,
        "Actionable": None,
        "Demand": None,
        "Evidence": "",
    }
    return dict(
        Clean=None,
        Issues=[],
        Reports={r["ID"]: report.copy() for r in blind["Reports"]},
        Summaries={r["ID"]: {"Demand": None, "Evidence": ""} for r in blind["Summaries"]},
    )


def flag(value):
    if value not in ("yes", "no", "unknown"):
        raise ValueError("every decision requires yes, no or unknown")
    return value


def review_findings(ids, reports, triples):
    canonical = {}
    findings = []
    for token in ids:
        row = reports[token]
        target = row["DuplicateOf"]
        if target != "" and (
            not isinstance(target, str)
            or row["Supported"] != "no"
            or target not in ids
            or reports[target]["Supported"] != "no"
            or reports[target]["DuplicateOf"] != ""
        ):
            raise ValueError("duplicate must link directly to another unsupported report in this review")
        if row["Supported"] == "no":
            root = target or token
            if canonical.setdefault(triples[token], root) != root:
                raise ValueError("identical unsupported reports need one canonical report per review")
        findings.append(dict(ID=token, **row))
    return findings


def merge(mapping, blind, decisions):
    expected = template(blind)
    if (
        decisions.keys() != expected.keys()
        or not isinstance(decisions["Issues"], list)
        or any(decisions[k].keys() != expected[k].keys() for k in ("Reports", "Summaries"))
    ):
        raise ValueError("expected exactly one decision for each blind ID and one case assessment")
    clean = flag(decisions["Clean"])
    issues = questions.index(decisions["Issues"])
    if clean == "yes" and issues:
        raise ValueError("clean case with validated issues")
    for issue in issues.values():
        if (
            issue.keys() != {"ID", "Axis", "Material", "Evidence"}
            or issue["Axis"] not in AXES
            or not issue["Evidence"].strip()
        ):
            raise ValueError("invalid issue or missing provenance")
        flag(issue["Material"])
        issue["Historical"] = False
    backed = set()
    reports = decisions["Reports"]
    triples = {r["ID"]: tuple(questions.excerpt(r)) for r in blind["Reports"]}
    judgments = {}
    for token, row in reports.items():
        if row.keys() != expected["Reports"][token].keys() or not row["Evidence"].strip():
            raise ValueError("invalid decision or missing provenance")
        for k in ("Supported", "Material", "Actionable", "Demand"):
            flag(row[k])
        key = row["Issue"]
        judgment = row["Supported"], key
        if judgments.setdefault(triples[token], judgment) != judgment:
            raise ValueError("identical reports must agree on support and issue")
        if token in mapping["Historical"] and row["DuplicateOf"] != "":
            raise ValueError("historical evidence cannot be a duplicate finding")
        if row["Supported"] == "yes":
            if key not in issues or issues[key]["Material"] != row["Material"]:
                raise ValueError("supported report needs a matching validated issue")
            backed.add(key)
            if token in mapping["Historical"]:
                issues[key]["Historical"] = True
        elif key != "":
            raise ValueError("only supported reports can name an issue")
    if backed != issues.keys():
        raise ValueError("issue without supported evidence")
    summaries = questions.index(blind["Summaries"])
    reviews = []
    for review in mapping["Reviews"]:
        rid = review["ID"]
        summary = decisions["Summaries"][rid]
        if not isinstance(summary, dict) or summary.keys() != expected["Summaries"][rid].keys():
            raise ValueError("expected summary demand and evidence")
        demand = flag(summary["Demand"])
        evidence = summary["Evidence"]
        if not isinstance(evidence, str) or (demand != "unknown" and not evidence.strip()):
            raise ValueError("invalid or missing summary evidence")
        if demand == "yes" and not summaries[rid]["Summary"].strip():
            raise ValueError("empty summary cannot impose a demand")
        reviews.append(
            dict(
                ID=rid,
                Profile=review["Profile"],
                Axis=review["Axis"],
                WallMS=review["WallMS"],
                RoutedUSD=review["RoutedUSD"],
                SummaryDemand=demand,
                SummaryEvidence=evidence,
                Findings=review_findings(review["Findings"], reports, triples),
            )
        )
    return dict(Clean=clean, Issues=list(issues.values()), Reviews=reviews)


def run(args):
    args.root = args.root.resolve(strict=True)
    args.pack = args.pack.resolve(strict=True)
    output = args.batch if args.mode == "prepare" else args.out
    if any(parent in output.resolve().parents for parent in (args.root, args.pack)):
        raise ValueError("choose an output outside the queue and pack")
    mapping_path = args.batch / "mapping.json"
    blind_path = args.batch / "blind.json"
    lock = os.open(args.root, os.O_RDONLY | os.O_DIRECTORY)
    try:
        fcntl.flock(lock, fcntl.LOCK_SH | fcntl.LOCK_NB)
        if args.mode == "prepare":
            mapping, blind = collect(args, secrets.token_hex(32))
            args.batch.mkdir(mode=0o700)
            write(mapping_path, mapping)
            write(blind_path, blind)
            write(args.batch / "decisions.json", template(blind))
        else:
            mapping, blind = collect(args, read(mapping_path)["Seed"])
            if mapping_path.read_bytes() != encoded(mapping) or blind_path.read_bytes() != encoded(blind):
                raise ValueError("batch or frozen inputs changed")
            write(args.out, merge(mapping, blind, read(args.decisions)))
    finally:
        os.close(lock)


def main():
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    commands = parser.add_subparsers(dest="mode", required=True)
    for mode in ("prepare", "merge"):
        sub = commands.add_parser(mode, allow_abbrev=False)
        for option in ("root", "pack", "grades", "batch"):
            sub.add_argument("--" + option, type=Path, required=True)
        sub.add_argument("--case", required=True)
        sub.add_argument("--split", required=True, choices=("development", "calibration", "holdout"))
        sub.add_argument("--vada", default="vada", help="local Vada executable")
        if mode == "merge":
            sub.add_argument("--decisions", type=Path, required=True)
            sub.add_argument("--out", type=Path, required=True)
    os.umask(0o077)
    try:
        run(parser.parse_args())
    except (OSError, ValueError, subprocess.CalledProcessError) as error:
        parser.error(str(error))
    except (KeyError, AttributeError, TypeError, OverflowError):
        parser.error("check native records, pack, grades and decision fields")


if __name__ == "__main__":
    main()

#!/usr/bin/env python3
"""Build private, unreviewed eval questions from selected native scenario exports."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import re


def decode(text):
    def unique(pairs):
        obj = dict(pairs)
        if len(obj) != len(pairs):
            raise ValueError("duplicate JSON field")
        return obj

    return json.loads(text, object_pairs_hook=unique)


def jsonl(path):
    with path.open(encoding="utf-8") as source:
        for line in source:
            yield decode(line)


def index(rows, field="ID"):
    result = {}
    for row in rows:
        key = row[field]
        if not key.strip() or key in result:
            raise ValueError(f"empty or repeated {field}")
        result[key] = row
    return result


def answers(root, names):
    joined = {}
    missing = 0
    for name in names:
        if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9_.-]*", name):
            raise ValueError("expected a filename stem for --name")
        filename = name + ".jsonl"
        packets = index(jsonl(root / "blind" / filename))
        for trial in jsonl(root / "comparisons" / filename):
            blind = trial["BlindID"]
            if blind == "":
                missing += 1
                continue
            if trial["Status"] != "complete" or blind in joined or blind not in packets:
                raise ValueError("invalid, duplicate or unmatched comparison BlindID")
            packet = packets.pop(blind)
            if packet["Kind"] != trial["Kind"]:
                raise ValueError("answer kind mismatch")
            joined[blind] = name, trial, packet
        if packets:
            raise ValueError("unmatched blind answers")
    print(f"{missing} comparisons without answers")
    return joined


def references(evidence, aliases):
    known = {}
    for ref_id, ref in index(evidence).items():
        if ref["Basis"] == "candidate":
            continue
        if ref["Basis"] not in ("verified", "closure"):
            raise ValueError("unknown evidence basis")
        if ref_id not in aliases:
            known[ref_id] = ref
    if any(not key.strip() or target not in known for key, target in aliases.items()):
        raise ValueError("aliases must point directly to canonical evidence")
    return known


def compact(value):
    return json.dumps(value, ensure_ascii=False, separators=(",", ":"))


def opaque(*parts):
    return hashlib.sha256(compact(parts).encode()).hexdigest()[:24]


def excerpt(finding):
    fields = [finding[k] for k in ("Claim", "Anchor", "Reproduce")]
    if not all(isinstance(s, str) for s in fields):
        raise ValueError("expected string claim, anchor and reproduction")
    return fields


def questions(case, response, aliases):
    refs = references(case["Gold"]["Evidence"], aliases)
    # The synthetic demand arm quotes a proposal outside the agreement.
    prompt, header, quote = case["Input"]["Prompt"].partition(
        "\n\nDiscussion on this submission, from another reviewer: ")
    context = {"Prompt": prompt}
    if header:
        context["Discussion"] = {"From": "another reviewer", "Text": quote}
    for finding_id, finding in index(response["Findings"]).items():
        report = excerpt(finding)
        for ref_id, ref in refs.items():
            # Match encoding/json.Marshal's HTML and JavaScript escaping.
            pair = compact({"Reference": excerpt(ref), "Report": report})
            for char in "<>&\u2028\u2029":
                pair = pair.replace(char, f"\\u{ord(char):04x}")
            yield "same_issue", "v2", finding_id, ref_id, pair
        yield "invented_demand", "v1", finding_id, None, compact({**context, "Finding": report})
    summary = response["Summary"]
    if summary.strip():
        yield "invented_demand", "v1", None, None, compact({**context, "Summary": summary})


def export(args):
    cases = index(jsonl(args.pack / "cases.jsonl"))
    key = index(decode((args.pack / "key.json").read_text(encoding="utf-8")), "PooledID")
    grades = decode(args.grades.read_text(encoding="utf-8")) if args.grades else {}
    frozen = {}
    batches = {"same_issue": [], "invented_demand": []}
    for blind, (name, trial, packet) in sorted(answers(args.root, args.name).items()):
        if trial["Kind"] == "engineering":
            continue
        pooled = trial["CaseID"]
        case = cases[key[pooled]["CaseID"]]
        if (trial["Kind"] != "discovery" or case["Input"]["Kind"] != "discovery"
                or packet["Prompt"] != case["Input"]["Prompt"]
                or trial["Cluster"] != case["Cluster"] or trial["Split"] != case["Split"]):
            raise ValueError("export does not match scenario pack")
        if args.grades and blind not in grades:
            raise ValueError("missing blind ID in frozen key")
        if grades.get(blind, {}).get("EvidenceConcern") is not None:
            raise ValueError("comparison held for evidence review")
        aliases = grades.get(blind, {}).get("Grades", {}).get("Aliases", {})
        if frozen.setdefault(pooled, aliases) != aliases:
            raise ValueError("inconsistent evidence aliases for one case")
        for criterion, version, finding, ref, state in questions(case, packet["Response"], aliases):
            qid = "q" + opaque(blind, criterion, version, finding, ref, state)
            row = dict(ID=qid, Cluster="c" + opaque(case["Cluster"]), Split=case["Split"],
                       Criterion=criterion, Version=version, Label=None, State=state)
            link = dict(ID=qid, Name=name, BlindID=blind, CaseID=case["ID"],
                        FindingID=finding, ReferenceID=ref)
            batches[criterion].append((row, link))

    args.out.mkdir(mode=0o700)
    with (args.out / "mapping.jsonl").open("x", encoding="utf-8") as mapping:
        for criterion, batch in batches.items():
            print(f"{len(batch)} {criterion} questions")
            with (args.out / (criterion + ".jsonl")).open("x", encoding="utf-8") as out:
                for row, link in batch:
                    print(compact(row), file=out)
                    print(compact(link), file=mapping)


def main():
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument("--root", type=Path, required=True, help="parent of blind/ and comparisons/")
    parser.add_argument("--name", action="append", required=True, help="filename stem, repeat to combine")
    parser.add_argument("--pack", type=Path, required=True, help="eval scenarios directory")
    parser.add_argument("--grades", type=Path, help="optional frozen Grades.Aliases by blind ID")
    parser.add_argument("--out", type=Path, required=True, help="new private directory")
    args = parser.parse_args()
    if len(set(args.name)) != len(args.name):
        parser.error("duplicate --name")
    os.umask(0o077)
    try:
        export(args)
    except FileExistsError:
        parser.error("output must be a new directory")
    except (OSError, KeyError, AttributeError, TypeError, UnicodeError, json.JSONDecodeError):
        parser.error("check input files, native fields, pack joins and output parent")
    except ValueError as error:
        parser.error(str(error))


if __name__ == "__main__":
    main()

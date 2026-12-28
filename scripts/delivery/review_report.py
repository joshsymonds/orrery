"""Read a full delivery inspect response on stdin. Never mutate a Design or its ledger."""

import argparse
import json
import sqlite3
import sys
from pathlib import Path


def usage(db, steps):
    if db is None or not steps:
        return {}
    # One row per finalized accounting request. Missing or partial evidence
    # must not look cheaper than a complete step.
    counts = {}
    for step, total, incomplete in db.execute("""
        SELECT step_id, sum(t.input_tokens + t.output_tokens + t.cache_read_tokens + t.cache_write_tokens),
               sum(CASE WHEN usage_state='complete' AND t.input_tokens + t.output_tokens +
                       t.cache_read_tokens + t.cache_write_tokens IS NOT NULL THEN 0 ELSE 1 END)
        FROM llm_trace t JOIN requests r ON r.id=t.request_id
        WHERE r.completed_at IS NOT NULL AND step_id IN (SELECT value FROM json_each(?))
        GROUP BY step_id
    """, (json.dumps(list(steps)),)):
        if not incomplete:
            counts[step] = total
    return counts


def closure(review, calls):
    lead = calls.get(review.get("execution"), {})
    task = lead.get("reviewTask", {})
    verdicts = {v["finding"]: v["result"] for v in task.get("verdicts", [])}
    if (review.get("stage") == "closure" and review.get("sealed") and task.get("sealed")
            and lead.get("state") == "ended" and not lead.get("stopped") and not lead.get("fault")
            and verdicts.keys() == set(review.get("blockers", []))):
        return verdicts
    return None


def escaped_defects(design):
    # Owners identify confirmed defects with a release Observation. Look at
    # recorded order, since two events can share a timestamp.
    releases = design.get("delivered", {}).get("releases", [])
    after, closed, result = set(), False, {}
    for entry in design.get("history", []):
        if entry.get("cause") == "fulfill":
            closed = True
        elif closed and entry.get("operationId", "").startswith("escape-"):
            after.add(entry["operationId"])
    for observation in design.get("observations", []):
        subject = observation.get("evidence", {}).get("subject", {})
        if (observation["id"] in after and subject.get("kind") == "SUBJECT_KIND_RELEASE"
                and subject.get("id") in releases):
            result.setdefault(subject["id"], []).append(observation["id"])
    return result


def report(design, db):
    escapes = escaped_defects(design)
    calls = {i["id"]: i for i in design.get("invocations", [])}
    counts = usage(db, calls)
    revisions = {c["submission"]["id"]: c["revision"] for c in design.get("candidates", [])}
    previous, settled, charged, rows = {}, {}, set(), []
    for review in design.get("reviews", []):
        candidate = review["candidate"]
        prior = review.get("prior", [])
        parents = [previous[p] for p in prior if p in previous]
        old = {revisions[p] for p in prior if p in revisions}
        earlier = set().union(*(settled.get(p, set()) for p in [candidate, *prior]))
        verdicts = closure(review, calls)
        fixed = {key for key, result in (verdicts or {}).items() if result == "fixed"}
        remaining = {key for key, result in (verdicts or {}).items() if result == "remaining"}
        settled[candidate] = fixed.union(review.get("carried", {}))
        previous[candidate] = review
        groups = review.get("delta", {}).get("groups", [])
        paths = {r["path"] for g in groups for r in g.get("primary", [])}
        start = max([int(p.get("sealed", 0)) for p in parents], default=0) or int(review.get("started", 0))
        end = int(review.get("sealed", 0))
        elapsed = end - start if start and end >= start else None
        steps = set(review.get("assignments", []))
        steps.update(key for key, i in calls.items() if i.get("base") in old
                     and i.get("cause") in ("correction", "reassemble"))
        steps.difference_update(charged)
        charged.update(steps)
        tokens = sum(counts[s] for s in steps) if steps and steps <= counts.keys() else None
        rows.append({
            "candidate": candidate, "conclusion": review.get("conclusion"),
            "fixed": len(fixed) if verdicts is not None else None,
            "remaining": len(remaining) if verdicts is not None else None,
            "regressed": sorted(earlier & remaining) if verdicts is not None else None,
            "files": len(paths), "primaryTokens": sum(int(g.get("primaryTokens", 0)) for g in groups),
            "elapsedMs": elapsed, "msPerFix": elapsed / len(fixed) if fixed and elapsed is not None else None,
            "steps": len(steps), "unmeasuredSteps": len(steps - counts.keys()), "tokens": tokens,
            "tokensPerFix": tokens / len(fixed) if fixed and tokens is not None else None,
            "afterDelivery": escapes.get(candidate),
        })
    return rows


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--ledger", type=Path, help="controller ledger.db")
    args = parser.parse_args()
    ledger = sqlite3.connect(args.ledger.resolve().as_uri() + "?mode=ro", uri=True) if args.ledger else None
    json.dump(report(json.load(sys.stdin)["design"], ledger), sys.stdout, indent=2)
    print()

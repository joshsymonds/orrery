#!/usr/bin/env python3
"""Run an ordered queue of single-specialist Vada campaigns."""

import argparse
import fcntl
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys


def hook_program(value):
    path = Path(value).absolute()
    if not path.is_file() or not os.access(path, os.X_OK):
        raise argparse.ArgumentTypeError(f"expected executable file: {path}")
    return path


def entries(directory, files=(), dirs=()):
    if directory.is_symlink():
        raise ValueError(f"unexpected symlink {directory}")
    found = set()
    if directory.exists():
        for path in directory.iterdir():
            if path.is_symlink() or not (path.name in files and path.is_file()
                                         or path.name in dirs and path.is_dir()):
                raise ValueError(f"unexpected queue entry {path}")
            found.add(path.name)
    return found


def inspect_run(run, variant, fingerprint):
    entries(run, {"manifest.json"}, {"000001"})
    trial = run / "000001"
    entries(trial, {"result.json", "seal.json", "worker-1.json"})
    data = (trial / "result.json").read_bytes()
    # campaign.Run seals the original bytes with the zero-based trial index.
    digest = hashlib.sha256(f"{fingerprint}/0/".encode() + data).hexdigest()
    if json.loads((trial / "seal.json").read_bytes()) != digest:
        raise ValueError(f"{trial}: incomplete, modified or from another plan")
    record = json.loads(data)
    result = record["Trial"]
    worker, = record["Workers"]
    if worker["Status"] == "harness_failure":
        raise ValueError(f"{trial}: reported harness failure, inspect worker-1.json before comparing")
    if (result["Status"] != "complete" or worker["Status"] != "complete"
            or worker["End"] != "done" or worker["Uncertain"] is not False):
        raise ValueError(f"{trial}: incomplete or uncertain outcome")
    if any(result[k] != variant[k] for k in ("Pipeline", "Model", "Harness", "Effort")):
        raise ValueError(f"{trial}: unexpected trial profile")
    model = variant["Model"]
    suffix = "-" + variant["Effort"]
    expected = {model}
    if variant["Harness"] == "antigravity" and not model.endswith(suffix):
        expected.add(model + suffix)
    if worker["ResolvedModel"] not in expected:
        raise ValueError(f"{trial}: unexpected worker model")


def plan(root, vada, *, require_complete=False):
    order = root / "ordered.list"
    if order.is_symlink() or not order.is_file():
        raise ValueError(f"expected regular file {order}")
    names = order.read_text().splitlines()
    if (not names or len(set(names)) != len(names)
            or any(not re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9._-]*", n) for n in names)):
        raise ValueError("expected unique safe names in ordered.list")
    entries(root / "configs", {n + ".json" for n in names})
    runs = entries(root / "runs", dirs=set(names))
    for name in entries(root / "logs", dirs=set(names)):
        log = entries(root / "logs" / name, {"run.log", "pending"})
        if name not in runs or log != {"run.log"}:
            raise ValueError(f"{name}: ambiguous dispatch, reconcile before continuing")
    for folder in ("blind", "comparisons"):
        entries(root / folder, {n + ".jsonl" for n in runs})

    completed, pending = [], []
    for name in names:
        config = root / "configs" / (name + ".json")
        preview = subprocess.check_output([*vada, "plan", "--config", config], text=True)
        print(name, preview.strip(), flush=True)
        match = re.fullmatch(r"1 trials, 1 steps, \S+ per trial, fingerprint ([a-f0-9]{64})\n?", preview)
        variant, = json.loads(config.read_bytes())["Variants"]
        if not match or not re.fullmatch("specialist-.+|engineering", variant["Pipeline"]):
            raise ValueError(f"{name}: expected one engineering or specialist trial and one step")
        run = root / "runs" / name
        flags = ["--config", config, "--dir", run]
        if name in runs:
            inspect_run(run, variant, match[1])
            if require_complete:
                manifest = json.loads((run / "manifest.json").read_bytes())
                if not re.fullmatch(match[1] + "/[a-f0-9]{64}", manifest):
                    raise ValueError(f"{name}: manifest does not match plan")
            completed.append((name, flags))
        elif require_complete:
            raise ValueError(f"{name}: missing run")
        else:
            pending.append((run, variant, match[1], flags))
    return completed, pending


def export(root, vada, name, flags, *, check_only=False):
    for verb, option, folder in (("blind", "--summaries", "blind"),
                                 ("compare", "--jsonl", "comparisons")):
        path = root / folder / (name + ".jsonl")
        data = subprocess.check_output([*vada, verb, *flags, option])
        if not isinstance(json.loads(data), dict):
            raise ValueError(f"{name}: invalid {verb} output")
        if check_only or path.exists():
            if path.read_bytes() != data:
                raise ValueError(f"{path}: export changed")
        else:
            with path.open("xb") as out:
                out.write(data)


def queue(args):
    root = args.root.resolve(strict=True)
    lock = os.open(root, os.O_RDONLY | os.O_DIRECTORY)
    fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
    pause = root / "pause"
    if not args.plan_only and pause.exists():
        return
    vada = [*args.vada, "eval"]
    completed, pending = plan(root, vada)
    if args.plan_only:
        return
    for folder in ("runs", "logs", "blind", "comparisons"):
        (root / folder).mkdir(exist_ok=True)

    # Check all retained exports before spending anything on new work.
    for name, flags in completed:
        export(root, vada, name, flags)

    for run, variant, fingerprint, flags in pending:
        name = run.name
        if pause.exists():
            return
        if args.pre_hook:
            subprocess.run([args.pre_hook, root, name, "pre"], check=True)
        if pause.exists():
            return
        if os.path.lexists(run):
            raise ValueError(f"{run}: appeared after planning")
        # Reserve before invoking even a wrapper that may fail without creating run.
        log = root / "logs" / name
        log.mkdir()
        output = log / "pending"
        with output.open("xb") as out:
            result = subprocess.run([*vada, "run", *flags], stdout=out, stderr=subprocess.STDOUT)
        if args.post_hook:
            subprocess.run([args.post_hook, root, name, "post", str(result.returncode)], check=True)
        result.check_returncode()
        inspect_run(run, variant, fingerprint)
        output.rename(log / "run.log")
        export(root, vada, name, flags)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("root", type=Path)
    parser.add_argument("--plan-only", action="store_true", help="check offline and exit")
    for phase in ("pre", "post"):
        parser.add_argument(f"--{phase}-hook", type=hook_program, metavar="PROGRAM")
    parser.add_argument("--vada", nargs="+", default=["vada"], help="command prefix, e.g. ./cmd ctl vada")
    os.umask(0o077)
    try:
        queue(parser.parse_args())
    except (OSError, ValueError, KeyError, TypeError, subprocess.CalledProcessError) as error:
        sys.exit(f"queue stopped: {error}")

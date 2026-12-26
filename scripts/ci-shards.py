#!/usr/bin/env python3
"""Partition the actual Go package and test lists. Never select by changed paths."""
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[1]
# Spread large packages across runners. The rest run as whole packages.
SPLIT = {"integration": 10, "enginehost": 2, "delivery": 2}
GROUPS = {**SPLIT, "unit": 4}


def shards():
    for group, count in GROUPS.items():
        for index in range(count):
            yield f"{group}-{index}"


def packages():
    lines = subprocess.check_output(["go", "list", "-f", "{{.Dir}}", "./..."], text=True)
    paths = {str(Path(line).relative_to(ROOT)) for line in lines.splitlines()}
    for name in SPLIT:
        paths.remove(f"internal/{name}")

    # Greedy by CPU budget, with a fixed allowance for starting each binary.
    budget = json.loads((ROOT / "testdata/test-budget.json").read_text())
    lanes = [[] for _ in range(GROUPS["unit"])]
    loads = [0.0] * len(lanes)
    for path in sorted(paths, key=lambda p: (-budget.get(p, 0), p)):
        i = loads.index(min(loads))
        lanes[i].append("./" + path)
        loads[i] += 1 + budget.get(path, 0)
    return sorted("./" + path for path in paths), lanes


def run(name):
    group, index = name.split("-")
    if group == "unit":
        inventory, lanes = packages()
        args = lanes[int(index)]
        executor = ROOT / "scripts/test-deadline.sh"
    else:
        args = ["./internal/" + group]
        executor = f"{Path(__file__).resolve()} exec {name}"
    # A race-instrumented process otherwise sleeps one second on every
    # successful exit, including helper processes spawned by the tests.
    os.environ.setdefault("GORACE", "atexit_sleep_ms=0")
    status = subprocess.call(["scripts/coverage.sh", "shard", name, str(executor), *args])
    if status:
        sys.exit(status)
    if group == "unit":
        write_inventory(name, inventory, args)


def write_inventory(name, inventory, selected):
    (ROOT / f"test-artifacts/ci/{name}.json").write_text(json.dumps([inventory, selected]))


def execute(name, binary, *args):
    # go test -exec runs in the package directory. Ask that very binary which
    # top-level tests, examples and fuzz seeds it has, including tagged files.
    group, index = name.split("-")
    listed = subprocess.check_output([binary, "-test.list=^(Test|Example|Fuzz)"], text=True)
    tests = sorted(t for t in listed.splitlines() if t.startswith(("Test", "Example", "Fuzz")))
    selected = tests[int(index)::SPLIT[group]]
    if not selected or any(not t.isidentifier() for t in tests):
        sys.exit(f"{name}: invalid test list or empty shard")
    print(f"{name}: running {len(selected)} of {len(tests)} tests", flush=True)
    write_inventory(name, tests, selected)
    pattern = "-test.run=^(" + "|".join(selected) + ")$"
    wrapper = str(ROOT / "scripts/test-deadline.sh")
    os.execv(wrapper, [wrapper, binary, *args, pattern])


def merge(directory):
    # Refuse partial runs, even if the remaining packages reach the coverage floor.
    for group, count in GROUPS.items():
        inventory = None
        seen = []
        for i in range(count):
            tests, selected = json.loads((directory / f"{group}-{i}.json").read_text())
            if inventory is not None and tests != inventory:
                sys.exit(f"{group}: runners listed different tests or packages")
            inventory = tests
            seen.extend(selected)
        if not seen or sorted(seen) != inventory:
            sys.exit(f"{group}: missing or repeated tests or packages")
    if not any(directory.glob("*.tmux")):
        sys.exit("no shard created a tmux socket directory")
    with open("coverage.out", "wb") as coverage, open("test-artifacts/test-budget.record", "wb") as record:
        coverage.write(b"mode: atomic\n")
        for name in shards():
            with (directory / f"{name}.out").open("rb") as profile:
                if profile.readline() != b"mode: atomic\n" or not profile.peek(1):
                    sys.exit(f"{name}: invalid or empty coverage")
                shutil.copyfileobj(profile, coverage)
            cpu = (directory / f"{name}.record").read_bytes()
            if not cpu:
                sys.exit(f"{name}: missing CPU measurements")
            record.write(cpu)


if __name__ == "__main__":
    command, *args = sys.argv[1:]
    if command == "matrix":
        print(json.dumps(list(shards())))
    elif command == "run" and args[0] in shards():
        run(*args)
    elif command == "exec":
        execute(*args)
    elif command == "merge":
        merge(Path(args[0]))
    else:
        sys.exit("expected matrix, run SHARD, exec SHARD BINARY ... or merge DIRECTORY")

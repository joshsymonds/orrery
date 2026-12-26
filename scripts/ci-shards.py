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
SPLIT = {"integration": 12, "enginehost": 3, "delivery": 3, "server": 2}
GROUPS = {"unit": 7, **SPLIT}


def shards():
    for group, count in GROUPS.items():
        for index in range(count):
            yield f"{group}-{index}"


def packages():
    lines = subprocess.check_output(["go", "list", "-f", "{{.Dir}}", "./..."], text=True)
    paths = {str(Path(line).relative_to(ROOT)) for line in lines.splitlines()}
    for name in SPLIT:
        paths.remove(f"internal/{name}")

    # Greedy by approximate hosted wall time. CPU budgets underweight packages
    # that wait on child processes. Unmeasured packages still get a slot.
    seconds = {
        "cmd/orreryd": 42, "internal/node": 34, "internal/fleethost": 32,
        "internal/store": 31, "internal/delivery/capture": 24, "cmd/orrery": 21,
        "internal/portable": 17, "internal/holder": 15, "internal/conversation": 13,
        "internal/open": 13, "internal/tui": 11, "internal/delivery/publication": 11,
    }
    lanes = [[] for _ in range(GROUPS["unit"])]
    loads = [0.0] * len(lanes)
    for path in sorted(paths, key=lambda p: (-seconds.get(p, 3), p)):
        i = loads.index(min(loads))
        lanes[i].append("./" + path)
        loads[i] += seconds.get(path, 3)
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
    # A split package is the only binary on its runner. Give its parallel
    # tests all four cores. Whole packages retain the normal test parallelism.
    flags = ["-p=3"] if group == "unit" else ["-p=4", "-parallel=4"]
    status = subprocess.call(["scripts/coverage.sh", "shard", name, str(executor), *flags, *args])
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

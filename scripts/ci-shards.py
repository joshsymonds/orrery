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
SPLIT = {"integration": 19, "enginehost": 3, "delivery": 3, "server": 2}
GROUPS = {"unit": 10, **SPLIT}


def shards():
    for group, count in GROUPS.items():
        for index in range(count):
            yield f"{group}-{index}"


def partition(items, count, seconds, default=1):
    # Greedy by observed wall time, with a stable tie break across runners.
    # Without timing estimates this is round-robin in name order.
    lanes = [[] for _ in range(count)]
    loads = [0] * count
    for item in sorted(items, key=lambda name: (-seconds.get(name, default), name)):
        i = loads.index(min(loads))
        lanes[i].append(item)
        loads[i] += seconds.get(item, default)
    return lanes


def packages():
    lines = subprocess.check_output(["go", "list", "-f", "{{.Dir}}", "./..."], text=True)
    paths = {str(Path(line).relative_to(ROOT)) for line in lines.splitlines()}
    for name in SPLIT:
        paths.remove(f"internal/{name}")

    # CPU budgets underweight packages that wait on child processes.
    seconds = {
        "cmd/orreryd": 60, "internal/node": 36, "internal/fleethost": 60,
        "internal/store": 60, "internal/delivery/capture": 24, "cmd/orrery": 27,
        "internal/portable": 17, "internal/holder": 15, "internal/conversation": 13,
        "internal/open": 13, "internal/tui": 35, "internal/delivery/publication": 11,
        "internal/delivery/rollout": 20, "internal/holderhost": 13, "internal/store/postgres": 11,
    }
    return sorted(paths), partition(paths, GROUPS["unit"], seconds, default=2)


def run(name):
    group, index = name.split("-")
    if group == "unit":
        inventory, lanes = packages()
        selected = lanes[int(index)]
        args = ["./" + path for path in selected]
        executor = ROOT / "scripts/test-deadline.sh"
    else:
        args = ["./internal/" + group]
        executor = f"{Path(__file__).resolve()} exec {name}"
    # Four-core hosted runners can run four parallel tests in one binary.
    # Limit concurrent whole packages to leave room for their database clusters.
    flags = ["-p=3" if group == "unit" else "-p=4", "-parallel=4"]
    status = subprocess.call(["scripts/coverage.sh", "shard", name, str(executor), *flags, *args])
    if status:
        sys.exit(status)
    if group == "unit":
        write_inventory(name, inventory, selected)


def write_inventory(name, inventory, selected):
    (ROOT / f"test-artifacts/ci/{name}.json").write_text(json.dumps([inventory, selected]))


def execute(name, binary, *args):
    # go test -exec runs in the package directory. Ask that very binary which
    # top-level tests, examples and fuzz seeds it has, including tagged files.
    group, index = name.split("-")
    listed = subprocess.check_output([binary, "-test.list=^(Test|Example|Fuzz)"], text=True)
    tests = sorted(t for t in listed.splitlines() if t.startswith(("Test", "Example", "Fuzz")))
    # The portability test builds a relay controller and restarts it with
    # two live nodes. That one test can take as long as a full group.
    seconds = {"TestDeliveryPortableRescue": 38}
    selected = partition(tests, SPLIT[group], seconds)[int(index)]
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

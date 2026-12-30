#!/usr/bin/env python3
"""Local go test -exec wrapper. Go still builds, enumerates and merges every package."""
import gzip
import hashlib
import os
from pathlib import Path
import re
import subprocess
import sys
import zlib

ROOT = Path(__file__).resolve().parents[1]


def read_fragment(slot, signature, package):
    try:
        with gzip.open(slot, "rb") as saved:
            if saved.readline() != signature:
                return None
            source, tmux, cpu, data = saved.read().split(b"\n", 3)
    except (FileNotFoundError, gzip.BadGzipFile, EOFError, ValueError, zlib.error):
        return None
    if tmux not in (b"0", b"1") or not re.fullmatch(re.escape(package.encode()) + rb" [0-9]+\.[0-9]+", cpu):
        return None
    if not data.startswith(b"mode: atomic\n") or not data.endswith(b"\n"):
        return None
    return source, tmux, cpu, data


def run(binary, *args):
    package = str(Path.cwd().relative_to(ROOT))
    cache = Path(os.environ["VADA_COVER_DIR"])
    slot = cache / (hashlib.sha256(package.encode()).hexdigest() + ".gz")
    profile = Path(next(a.split("=", 1)[1] for a in args if a.startswith("-test.coverprofile=")))
    record = Path(os.environ["VADA_TEST_CPU_FILE"])
    # The executable identifies its compiled Go dependencies. Source scanners
    # and tests that build separate commands also depend on external Go files.
    production = os.environ["VADA_COVER_INPUTS"]
    tree = os.environ["VADA_COVER_FIXTURES"]
    holders = (record.parent / "holders").read_text().splitlines()
    if package in ("internal/hostexec", "internal/engine"):
        tree = os.environ["VADA_COVER_ALL"]
    elif package in ("internal/integration", "internal/tmuxconf") or str(Path.cwd()) in holders:
        tree = production
    current_map = record.parent / "current-map"
    with open(binary, "rb") as f:
        key = hashlib.file_digest(f, "sha256")
    key.update(tree.encode())
    # TestPaneWorkSourceHoldsNoAgentCalls parses every node Go source,
    # including test files and files excluded by the current build.
    if package == "internal/server":
        for path in sorted((ROOT / "internal/node").glob("*.go")):
            if path.is_file():
                key.update(os.fsencode(path.name) + b"\0" + hashlib.sha256(path.read_bytes()).digest())
    # TestWatchIdleReply builds the fleet helper outside the test binary.
    # Include its local Go dependencies without invalidating delivery for
    # unrelated production edits. Non-Go inputs already enter via fixtures.
    if package == "internal/delivery":
        dirs = subprocess.check_output(
            ["go", "list", "-deps", "-f", "{{if and .Module .Module.Main}}{{.Dir}}{{end}}",
             "./scripts/delivery/fleet"], cwd=ROOT, text=True,
        )
        for directory in sorted(dirs.splitlines()):
            for path in sorted(Path(directory).glob("*.go")):
                if path.is_file() and not path.name.endswith("_test.go"):
                    key.update(os.fsencode(path.relative_to(ROOT)) + b"\0" + hashlib.sha256(path.read_bytes()).digest())
    for arg in args:
        # The runner always writes artifacts to the same checkout-relative
        # directory. Only its absolute prefix changes between scheduled runs.
        if arg == f"-test.outputdir={ROOT}/test-artifacts":
            arg = "-test.outputdir=test-artifacts"
        if not arg.startswith(("-test.coverprofile=", "-test.gocoverdir=")):
            key.update(b"\0" + os.fsencode(arg))
    for name in ("GOFLAGS", "GOMAXPROCS", "GORACE", "GODEBUG", "VADA_TEST_PG_TMPDIR", "PATH"):
        key.update(b"\0" + os.fsencode(os.getenv(name, "")))
    signature = key.hexdigest().encode() + b"\n"
    if os.getenv("VADA_COVER_READ"):
        fragment = read_fragment(slot, signature, package)
        if fragment:
            source, tmux, cpu, data = fragment
            # -coverpkg=./... includes zeroes even for unlinked packages.
            # Only a current map may supply those coordinates. Hits belong
            # to this exact binary, including its compiled dependencies.
            if source == production.encode():
                current_map.touch()
            else:
                data = b"".join(line for line in data.splitlines(True) if not line.endswith(b" 0\n"))
            profile.write_bytes(data)
            with record.open("ab") as out:
                out.write(cpu + b"\n")
            with (record.parent / "reused").open("a") as out:
                out.write(package + "\n")
            if tmux == b"1":
                (record.parent / "reused-tmux").touch()
            return 0

    # A failed retry must never uncover an older successful result.
    slot.unlink(missing_ok=True)
    scratch = Path(os.environ["TMUX_TMPDIR"]) / str(os.getpid())
    scratch.mkdir()
    measured = scratch / "cpu"
    env = dict(os.environ, VADA_TEST_CPU_FILE=str(measured), TMUX_TMPDIR=str(scratch))
    status = subprocess.call([ROOT / "scripts/test-deadline.sh", binary, *args], env=env)
    cpu = measured.read_bytes()
    with record.open("ab") as out:
        out.write(cpu)
    if status == 0 and profile.exists():
        data = profile.read_bytes()
        if data.startswith(b"mode: atomic\n"):
            current_map.touch()
            tmux = (scratch / f"tmux-{os.getuid()}").is_dir()
            with gzip.open(slot, "wb", compresslevel=1) as saved:
                saved.write(signature + production.encode() + b"\n" + (b"1\n" if tmux else b"0\n") + cpu + data)
    return status


if __name__ == "__main__":
    sys.exit(run(*sys.argv[1:]))

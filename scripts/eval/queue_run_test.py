import fcntl
import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

DRIVER = Path(__file__).with_name("queue_run.py")
VARIANT = dict(Agent="eval-a", Model="example", Harness="muse", Effort="high",
               Pipeline="specialist-controls")
FINGERPRINT = "a" * 64


def seal(run, variant=VARIANT, status="complete", **changes):
    trial = run / "000001"
    trial.mkdir(parents=True)
    (run / "manifest.json").write_text(json.dumps(FINGERPRINT + "/" + "b" * 64))
    worker = dict(Status="complete", End="done", ResolvedModel=variant["Model"], Uncertain=False)
    worker.update(changes)
    profile = {k: variant[k] for k in ("Pipeline", "Model", "Harness", "Effort")}
    record = dict(Trial=dict(profile, Status=status, Kind="discovery", Repeat=1), Workers=[worker])
    data = (json.dumps(record) + "\n").encode()
    (trial / "result.json").write_bytes(data)
    digest = hashlib.sha256((FINGERPRINT + "/0/").encode() + data).hexdigest()
    (trial / "seal.json").write_text(json.dumps(digest))


def fake_vada(verb, config_flag, config, *args):
    config = Path(config)
    root, name = config.parent.parent, config.stem
    run = root / "runs" / name
    flags = {"plan": [], "run": [], "blind": ["--summaries"], "compare": ["--jsonl"]}
    assert config_flag == "--config" and config.is_absolute()
    assert list(args) == ([] if verb == "plan" else ["--dir", str(run)] + flags[verb])
    with (root / "calls").open("a") as log:
        print(verb, name, file=log)
    if verb == "plan":
        count = 2 if (root / ("multi-" + name)).exists() else 1
        print(f"{count} trials, {count} steps, 1m0s per trial, fingerprint {FINGERPRINT}")
    elif verb == "run":
        assert run.parent.is_dir() and not run.exists()
        print("dispatch")
        if (root / "lost").exists():
            sys.exit(3)
        seal(run, Status="blocked" if (root / "blocked").exists() else "complete")
    else:
        print('{"ID":"x"}' if verb == "blind" else '{"BlindID":"x"}')
        if (root / "fail-export").exists():
            sys.exit(4)


class QueueTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        (self.root / "configs").mkdir()
        self.order = self.root / "ordered.list"
        self.order.write_text("z-1\na_2\n")
        for name in self.order.read_text().splitlines():
            (self.root / "configs" / (name + ".json")).write_text(
                json.dumps(dict(Variants=[VARIANT], Repeats=1)))
        self.trace = self.root / "calls"
        self.trace.touch()
        self.run_dir = self.root / "runs/z-1"

    def queue(self, *args, fail=False):
        result = subprocess.run([sys.executable, DRIVER, self.root, *args, "--vada",
                                 sys.executable, __file__, "ctl", "vada"],
                                capture_output=True, text=True, timeout=10, cwd=self.root)
        self.assertNotIn("Traceback", result.stderr)
        self.assertEqual(result.returncode != 0, fail, result.stderr)
        return self.trace.read_text().splitlines()

    def test_plan_all_before_dispatch(self):
        self.assertEqual(self.queue("--plan-only"), ["plan z-1", "plan a_2"])
        self.assertFalse((self.root / "runs").exists())
        (self.root / "multi-a_2").touch()
        self.assertNotIn("run z-1", self.queue(fail=True))

    def test_order_exports_and_restart(self):
        calls = self.queue()
        self.assertEqual(calls, ["plan z-1", "plan a_2", "run z-1", "blind z-1", "compare z-1",
                                 "run a_2", "blind a_2", "compare a_2"])
        for folder, key in [("blind", "ID"), ("comparisons", "BlindID")]:
            output = self.root / folder / "z-1.jsonl"
            self.assertEqual(json.loads(output.read_text()), {key: "x"})
            self.assertEqual(output.stat().st_mode & 0o077, 0)
        self.assertIn("dispatch", (self.root / "logs/z-1/run.log").read_text())
        self.assertEqual(self.queue().count("run z-1"), 1)

    def test_engineering_cell(self):
        variant = dict(VARIANT, Pipeline="engineering")
        (self.root / "configs/z-1.json").write_text(json.dumps(dict(Variants=[variant], Repeats=1)))
        seal(self.run_dir, variant)
        self.assertIn("blind z-1", self.queue())

    def test_bad_queue(self):
        for order in ["", "z-1\nz-1", "../z-1", ".", "/a", "z-1\nbad name"]:
            self.order.write_text(order)
            self.assertEqual(self.queue(fail=True), [])

    def test_pause_and_hooks(self):
        (self.root / "pause").touch()
        self.assertEqual(self.queue(), [])
        (self.root / "pause").unlink()
        hook = self.root / "operator check"
        hook.write_text('#!/bin/sh\necho "$2 $3 $4" >> "$1/calls"\ntouch "$1/pause"\n')
        hook.chmod(0o700)
        self.assertNotIn("run z-1", self.queue("--pre-hook", hook))
        (self.root / "pause").unlink()
        self.assertEqual(self.queue("--post-hook", "./operator check")[-4:],
                         ["run z-1", "z-1 post 0", "blind z-1", "compare z-1"])
        self.assertNotIn("run a_2", self.trace.read_text())

    def test_hook_failures(self):
        hook = self.root / "check"
        self.assertNotIn("run z-1", self.queue("--post-hook", hook, fail=True))
        hook.write_text("#!/bin/sh\nexit 1\n")
        hook.chmod(0o700)
        self.assertNotIn("run z-1", self.queue("--pre-hook", hook, fail=True))
        self.queue("--post-hook", hook, fail=True)
        self.assertEqual([c for c in self.queue(fail=True) if not c.startswith("plan")],
                         ["run z-1"])

    def test_locked(self):
        fd = os.open(self.root, os.O_RDONLY)
        self.addCleanup(os.close, fd)
        fcntl.flock(fd, fcntl.LOCK_EX)
        self.assertEqual(self.queue(fail=True), [])

    def test_unknown_and_unfinished_work_anywhere_stops_queue(self):
        unknown = self.root / "runs/unknown"
        unknown.mkdir(parents=True)
        self.assertNotIn("run z-1", self.queue(fail=True))
        unknown.rename(self.root / "runs/a_2")
        self.assertNotIn("run z-1", self.queue(fail=True))

    def test_uncertain_launch_without_run_dir_is_never_retried(self):
        (self.root / "lost").touch()
        self.queue(fail=True)
        self.assertTrue((self.root / "logs/z-1/pending").is_file())
        self.assertEqual(self.queue(fail=True).count("run z-1"), 1)

    def test_reported_harness_failure_stops_before_next_run(self):
        seal(self.run_dir, status="harness_failure", Status="harness_failure", End="returned")
        self.assertFalse(any(c.startswith("run") for c in self.queue(fail=True)))

    def test_failed_worker_is_never_exported(self):
        (self.root / "blocked").touch()
        self.queue(fail=True)
        self.assertEqual([c for c in self.queue(fail=True) if not c.startswith("plan")],
                         ["run z-1"])

    def test_wrong_model_checked_before_export(self):
        seal(self.run_dir, ResolvedModel="example-high")
        self.assertNotIn("blind z-1", self.queue(fail=True))

    def test_antigravity_effort_and_uncertain_outcome(self):
        variant = dict(VARIANT, Harness="antigravity")
        (self.root / "configs/z-1.json").write_text(json.dumps(dict(Variants=[variant], Repeats=1)))
        seal(self.run_dir, variant, ResolvedModel="example-high")
        seal(self.root / "runs/a_2", Uncertain=True)
        self.assertEqual(self.queue(fail=True), ["plan z-1", "plan a_2"])

    def test_incomplete_trial(self):
        seal(self.run_dir, status="timeout")
        self.assertNotIn("blind z-1", self.queue(fail=True))

    def test_modified_record(self):
        seal(self.run_dir)
        with (self.run_dir / "000001/result.json").open("ab") as record:
            record.write(b" ")
        self.assertNotIn("blind z-1", self.queue(fail=True))

    def test_conflicting_export_stops_new_dispatch(self):
        seal(self.root / "runs/a_2")
        output = self.root / "blind/a_2.jsonl"
        output.parent.mkdir()
        output.write_text("{}\n")
        self.assertNotIn("run z-1", self.queue(fail=True))
        self.assertEqual(output.read_text(), "{}\n")

    def test_export_error_preserves_run_without_partial_output(self):
        (self.root / "fail-export").touch()
        self.queue(fail=True)
        self.assertFalse((self.root / "blind/z-1.jsonl").exists())
        (self.root / "fail-export").unlink()
        self.assertEqual(self.queue().count("run z-1"), 1)


if __name__ == "__main__":
    if sys.argv[1:4] == ["ctl", "vada", "eval"]:
        fake_vada(*sys.argv[4:])
    else:
        unittest.main()

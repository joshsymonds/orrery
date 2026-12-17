"""Rehearse the actual offline provisioning entry point under peer auth."""

from contextlib import closing
from pathlib import Path
import json
import os
import sqlite3
import subprocess
import tempfile
import unittest

from cluster import HERE


class ProvisionTest(unittest.TestCase):
    def test_stage_verified_private_cluster(self):
        with tempfile.TemporaryDirectory() as tmp:
            snapshot = Path(tmp) / "snapshot.db"
            with closing(sqlite3.connect(snapshot)) as source:
                source.executescript((HERE.parent / "schema.sql").read_text())
                source.execute("INSERT INTO sessions(id,server,pane) VALUES ('first','host','pane')")
                source.commit()
            staged = Path(tmp) / "stage"
            args = ["bash", str(HERE / "provision.sh"), str(snapshot), str(staged)]
            env = dict(os.environ, PGHOST="/must-not-use", PGPORT="3333", PGUSER="wrong")
            completed = subprocess.run(args, capture_output=True, env=env, text=True)
            self.assertEqual(completed.returncode, 0, completed.stderr)
            self.assertTrue((staged / "verified").exists())
            self.assertFalse((staged / "pgdata/postmaster.pid").exists())
            self.assertFalse(Path(str(snapshot) + ".postgres").exists())
            report = json.loads((staged / "verified.json").read_text())
            self.assertEqual(report["tables"]["sessions"]["count"], 1)
            self.assertNotEqual(subprocess.run(args, capture_output=True, env=env).returncode, 0)

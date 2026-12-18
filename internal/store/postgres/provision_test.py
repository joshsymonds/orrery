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
from activate import activate


class ProvisionTest(unittest.TestCase):
    def test_stage_verified_private_cluster(self):
        with tempfile.TemporaryDirectory() as tmp:
            snapshot = Path(tmp) / "snapshot.db"
            with closing(sqlite3.connect(snapshot)) as source:
                source.executescript("BEGIN;\n" + (HERE.parent / "schema.sql").read_text() + "\nCOMMIT;")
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

            # A rehearsal from before the last source change cannot be promoted.
            original = snapshot.read_bytes()
            snapshot.write_bytes(original + b"changed")
            socket = Path(tmp) / "socket"
            with self.assertRaisesRegex(ValueError, "changed"):
                activate(snapshot, staged, socket)
            self.assertEqual(snapshot.read_bytes(), original + b"changed")
            snapshot.write_bytes(original)
            wal = Path(str(snapshot) + "-wal")
            wal.touch()
            with self.assertRaisesRegex(ValueError, "sidecar"):
                activate(snapshot, staged, socket)
            wal.unlink()
            activate(snapshot, staged, socket)
            self.assertEqual((staged / "source.db").read_bytes(), original)
            self.assertTrue((snapshot.parent / "pgdata" / "PG_VERSION").exists())
            locator = Path(str(snapshot) + ".postgres")
            self.assertEqual(json.loads(locator.read_text())["Socket"], str(socket))
            self.assertEqual(locator.stat().st_mode & 0o777, 0o600)
            with closing(sqlite3.connect(snapshot)) as old:
                self.assertGreater(old.execute("SELECT max(version_id) FROM goose_db_version").fetchone()[0], 256)
            with self.assertRaises(ValueError):
                activate(snapshot, staged, socket)

    def test_start_fresh_requires_an_independent_matching_backup(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            stage, socket = root / "stage", root / "socket"
            original, backup = root / "orrery.db", root / "backup.db"
            with closing(sqlite3.connect(original)) as db:
                db.executescript("BEGIN;\n" + (HERE.parent / "schema.sql").read_text() + "\nCOMMIT;")
                db.execute("INSERT INTO sessions(id,server,pane) VALUES ('archive','host','pane')")
                db.commit()
            args = ["bash", str(HERE / "provision.sh"), "--fresh", str(stage)]
            completed = subprocess.run(args, capture_output=True, text=True)
            self.assertEqual(completed.returncode, 0, completed.stderr)
            self.assertEqual(json.loads((stage / "verified.json").read_text())["tables"]["sessions"]["count"], 0)
            with self.assertRaisesRegex(ValueError, "changed"):
                activate(original, stage, socket)
            backup.hardlink_to(original)
            with self.assertRaisesRegex(ValueError, "independent"):
                activate(original, stage, socket, fresh_backup=backup)
            backup.unlink()
            backup.write_bytes(b"wrong")
            backup.chmod(0o600)
            with self.assertRaisesRegex(ValueError, "backup"):
                activate(original, stage, socket, fresh_backup=backup)
            backup.write_bytes(original.read_bytes())
            activate(original, stage, socket, fresh_backup=backup)
            self.assertEqual((stage / "source.db").read_bytes(), backup.read_bytes())
            self.assertTrue((root / "orrery.db.postgres").exists())

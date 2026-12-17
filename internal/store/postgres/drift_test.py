"""Detect a change to the final SQLite schema accepted by the importer."""

from hashlib import sha256
from pathlib import Path
import unittest

STORE = Path(__file__).resolve().parent.parent


class SourceContractTest(unittest.TestCase):
    def test_source_inventory(self):
        groups = [
            ([STORE / "schema.sql"], "bff904ac85d386bb4ba787f74a20c7b7470d4b7c213fb8b7267b25b5a24dd6a9"),
            (list(STORE.glob("migrations/*.sql")), "f9c3cfb876f57a56d52f8a4c85a5380b3f4bb070e988d75ab72b74d877efbf3e"),
        ]
        for files, pin in groups:
            digest = sha256()
            for file in sorted(files):
                digest.update(file.relative_to(STORE).as_posix().encode() + b"\0")
                digest.update(file.read_bytes() + b"\0")
            self.assertEqual(digest.hexdigest(), pin, f"review the port for changes to {files[:1]}")


if __name__ == "__main__":
    unittest.main()

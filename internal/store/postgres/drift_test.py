"""Catch incoming changes to the SQLite source during the off-main port."""

from hashlib import sha256
from pathlib import Path
import re
import unittest

STORE = Path(__file__).resolve().parent.parent


class SourceContractTest(unittest.TestCase):
    def test_source_inventory(self):
        # Reviewed inputs at 513b517d7. On drift, port the changed statements
        # or schema and exercise the updated snapshot before moving the pin.
        groups = [
            ([STORE / "schema.sql"], "bff904ac85d386bb4ba787f74a20c7b7470d4b7c213fb8b7267b25b5a24dd6a9"),
            (list(STORE.glob("migrations/*.sql")), "f9c3cfb876f57a56d52f8a4c85a5380b3f4bb070e988d75ab72b74d877efbf3e"),
            ([STORE / "queries.sql", *STORE.glob("queries/*.sql")],
             "23ae54d0df332cb53703104362bc853c628156a1f436680b029f1d7aeedea788"),
            ([file for file in STORE.glob("*.go") if not file.name.endswith("_test.go")
              and re.search(r"\b(?:Exec|Query|QueryRow)(?:Context)?\(", file.read_text())],
             "2c537f537398c30928734a7605595f2d685a93a289858aeae5896353ed99090c"),
        ]
        for files, pin in groups:
            digest = sha256()
            for file in sorted(files):
                digest.update(file.relative_to(STORE).as_posix().encode() + b"\0")
                digest.update(file.read_bytes() + b"\0")
            self.assertEqual(digest.hexdigest(), pin, f"review the port for changes to {files[:1]}")


if __name__ == "__main__":
    unittest.main()

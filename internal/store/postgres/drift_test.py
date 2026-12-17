"""Catch incoming changes to the SQLite source during the off-main port."""

from hashlib import sha256
from pathlib import Path
import unittest

STORE = Path(__file__).resolve().parent.parent


class SourceContractTest(unittest.TestCase):
    def test_source_inventory(self):
        # Reviewed inputs at 1644db9bc. On drift, port the changed statements
        # or schema and exercise the updated snapshot before moving the pin.
        groups = [
            ([STORE / "schema.sql"], "0638e46e56d868de55cc3bb3295d4bb5843cfc3f2b0dfba1a2a999edcb256ddb"),
            (list(STORE.glob("migrations/*.sql")), "e4c0f90be18315267f2f48e82aa730d1bfb4c3919a76a03b7c750370d3fb6b91"),
            ([STORE / "queries.sql", *STORE.glob("queries/*.sql")],
             "59c9a8ae7c6067fc6263eaaef717a07c6b1f7503c8fb9473d6b7e99c30f9244d"),
        ]
        for files, pin in groups:
            digest = sha256()
            for file in sorted(files):
                digest.update(file.relative_to(STORE).as_posix().encode() + b"\0")
                digest.update(file.read_bytes() + b"\0")
            self.assertEqual(digest.hexdigest(), pin, f"review the port for changes to {files[:1]}")


if __name__ == "__main__":
    unittest.main()

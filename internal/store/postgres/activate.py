"""Install a verified, stopped cluster after all controller services are stopped."""

import argparse
from contextlib import closing
from hashlib import file_digest
import json
import os
from pathlib import Path
import sqlite3
import tempfile


def checksum(path):
    with path.open("rb") as src:
        return file_digest(src, "sha256").hexdigest()


def sync_directory(directory):
    fd = os.open(directory, os.O_DIRECTORY | os.O_RDONLY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def activate(source, stage, socket, *, fresh_backup=None):
    """Install an exact import or a verified empty cluster with an independent archive."""
    target = source.parent / "pgdata"
    locator = Path(str(source) + ".postgres")
    cluster = stage / "pgdata"
    archived = stage / "source.db"
    if not socket.is_absolute() or source.is_symlink() or cluster.is_symlink():
        raise ValueError("require local files and absolute socket directory")
    if any(os.path.lexists(path) for path in (target, locator, archived, cluster / "postmaster.pid")):
        raise ValueError("target exists or staged PostgreSQL is running")
    if any(os.path.lexists(str(source) + suffix) for suffix in ("-journal", "-wal", "-shm")):
        raise ValueError("SQLite sidecar present, stop services and consolidate before provisioning")
    if source.stat().st_dev != stage.stat().st_dev or stage.stat().st_mode & 0o077:
        raise ValueError("require a private staging directory on the controller filesystem")
    report = (stage / "verified.json").read_bytes()
    if report != (stage / "import.json").read_bytes() or (
        checksum(cluster / "global/pg_control") != (stage / "verified").read_text().split()[0]
    ):
        raise ValueError("staged database or verification report changed")
    seal = json.loads(report)
    if fresh_backup is not None:
        empty = stage / "empty.db"
        if not empty.is_file() or checksum(empty) != seal["source_sha256"]:
            raise ValueError("expected a verified fresh cluster")
        seeded = {"pending_notice_ids", "fleet_ruling_head", "usage_account_revision"}
        if any(info["count"] != int(name in seeded) for name, info in seal["tables"].items()):
            raise ValueError("nonempty controller in fresh stage")
        if (fresh_backup.is_symlink() or not fresh_backup.is_file() or fresh_backup.samefile(source)
                or fresh_backup.stat().st_mode & 0o077):
            raise ValueError("require an independent private backup")
        if checksum(fresh_backup) != checksum(source):
            raise ValueError("backup differs from stopped SQLite source")
    elif checksum(source) != seal["source_sha256"]:
        raise ValueError("stopped SQLite source changed since import")
    with tempfile.TemporaryDirectory(dir=stage) as tmp:
        marker = Path(tmp) / "retired.db"
        with closing(sqlite3.connect(marker)) as db:
            # The old writer checks the Goose version before starting migrations.
            db.executescript("""
                PRAGMA journal_mode=WAL;
                CREATE TABLE goose_db_version (
                    id INTEGER PRIMARY KEY AUTOINCREMENT, version_id INTEGER NOT NULL,
                    is_applied INTEGER NOT NULL, tstamp TIMESTAMP DEFAULT (datetime('now')));
                INSERT INTO goose_db_version(version_id, is_applied) VALUES (0,1),(999,1);
            """)
        marker.chmod(0o600)
        config = Path(tmp) / "location"
        with config.open("x") as out:
            os.fchmod(out.fileno(), 0o600)
            json.dump(dict(Socket=str(socket), Reader="orrery_reader", Writer="orrery_writer",
                           Database="orrery"), out)
            out.flush()
            os.fsync(out.fileno())
        # Pin the original inode before replacing the old name. A crash never
        # leaves an absent path at which an older writer could make a new DB.
        os.link(source, archived)
        sync_directory(stage)
        cluster.rename(target)
        marker.replace(source)
        sync_directory(source.parent)
        os.link(config, locator)
        sync_directory(source.parent)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("source", type=Path)
    parser.add_argument("stage", type=Path)
    parser.add_argument("socket", type=Path)
    parser.add_argument("--fresh-backup", type=Path,
                        help="start empty and retain the stopped source in this independent backup")
    args = parser.parse_args()
    activate(args.source, args.stage, args.socket, fresh_backup=args.fresh_backup)

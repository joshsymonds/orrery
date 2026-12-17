"""A private PostgreSQL instance shared by one test class."""

import os
from pathlib import Path
import sqlite3
import subprocess
import tempfile
import unittest
from unittest.mock import patch

HERE = Path(__file__).resolve().parent


class Cluster(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.source = sqlite3.connect(":memory:")
        cls.addClassCleanup(cls.source.close)
        cls.source.executescript((HERE.parent / "schema.sql").read_text())
        # initdb, pg_ctl and psql must never inherit a service or connection
        # string. Use a private socket, no TCP, and a short socket path.
        parent = tempfile.gettempdir()
        if len(os.fsencode(parent)) + len("/orrery-pg-XXXXXXXX/.s.PGSQL.5432") >= 104:
            parent = "/tmp"
        private = tempfile.TemporaryDirectory(prefix="orrery-pg-", dir=parent)
        cls.addClassCleanup(private.cleanup)
        root = Path(private.name)
        cls.env = {key: value for key, value in os.environ.items() if not key.startswith("PG")}
        cls.env.update(PGDATA=str(root / "data"), PGHOST=str(root), PGUSER="fixture",
                       PGDATABASE="postgres", LC_ALL="C")
        # libpq inside the Python process reads the same variables as psql.
        cls.enterClassContext(patch.dict(os.environ, cls.env, clear=True))
        cls.run_pg("initdb", "-U", "fixture", "--auth-local=trust", "--auth-host=reject",
                   "-E", "UTF8", "--no-locale")
        with (root / "data/postgresql.conf").open("a") as config:
            config.write("\nlisten_addresses = ''\n")
            config.write("unix_socket_directories = '%s'\n" % str(root).replace("'", "''"))
        cls.run_pg("pg_ctl", "-w", "-l", str(root / "log"), "start")
        cls.addClassCleanup(cls.run_pg, "pg_ctl", "-w", "-m", "fast", "stop")

    @classmethod
    def run_pg(cls, *args, sql=None):
        return subprocess.run(args, env=cls.env, check=True, text=True, input=sql,
                              stdout=subprocess.PIPE).stdout

    @classmethod
    def sql(cls, statement):
        return cls.run_pg("psql", "-XAtq", "-v", "ON_ERROR_STOP=1", sql=statement).splitlines()

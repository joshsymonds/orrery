"""Check actual privileges independently of the client connection defaults."""

import unittest

import psycopg

from cluster import Cluster, HERE


class RoleTest(Cluster):
    @classmethod
    def setUpClass(cls):
        super().setUpClass()
        cls.sql("CREATE ROLE app LOGIN; CREATE ROLE audit LOGIN; CREATE ROLE unrelated LOGIN;")
        cls.sql((HERE / "baseline.sql").read_text())
        cls.sql((HERE / "changes.sql").read_text())

    def connect(self, role):
        pg = psycopg.connect(host=self.env["PGHOST"], user=role, dbname="postgres", autocommit=True)
        self.addCleanup(pg.close)
        return pg

    def test_reader_and_writer(self):
        self.run_pg("psql", "-Xq", "-v", "ON_ERROR_STOP=1", "-v", "writer=app", "-v", "reader=audit",
                    sql=(HERE / "roles.sql").read_text())
        writer, reader = self.connect("app"), self.connect("audit")
        with writer.transaction():
            writer.execute("SELECT orrery_internal.begin_write('prompt')")
            writer.execute("""
                INSERT INTO events(session_id,kind,at,payload)
                VALUES ('s','engine_prompt',1,'{"text":"hello"}')
            """)
            self.assertEqual(writer.execute("SELECT orrery_internal.finish_write()").fetchone()[0]["seq"], 1)
        self.assertEqual(reader.execute("""
            SELECT orrery_internal.project_json(payload)->>'text' FROM events""").fetchone(), ("hello",))
        for db in (reader, writer):
            db.execute("SELECT version,digest FROM orrery_internal.controller_schema")
            for statement in ("UPDATE orrery_internal.controller_schema SET version=4",
                              "ALTER TABLE events DISABLE TRIGGER ALL",
                              "CREATE TABLE public.forged(seq bigint)"):
                with self.subTest(query=statement, role=db.info.user), self.assertRaises(psycopg.errors.InsufficientPrivilege):
                    db.execute(statement)
        for statement in ("SELECT orrery_internal.begin_write()", "DELETE FROM events",
                          "UPDATE orrery_internal.stream_heads SET high=0"):
            with self.subTest(query=statement), self.assertRaises(psycopg.errors.InsufficientPrivilege):
                reader.execute(statement)
        with self.assertRaises(psycopg.OperationalError):
            self.connect("unrelated")


if __name__ == "__main__":
    unittest.main()

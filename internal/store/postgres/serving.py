"""PostgreSQL side of coordinated cutover, under the executor's exclusive lock.

The executor fences systemd and controller restarts, verifies the image and
owns writes-possible. The unit keeps its fixed -D argument and all its other
settings. After enable the operation's copy is permanent serving storage.
Recover with the original three paths. A missing temporary postmaster
requires a known identity, clean shutdown and an unoccupied endpoint.
"""
import ctypes
import hashlib
import json
import os
from pathlib import Path
import shlex
import stat
import subprocess
import tempfile


HBA = """local all orrery_writer reject
local all orrery_owner peer map=controller
local orrery orrery_reader peer map=controller
"""


def sync_directory(path):
    fd = os.open(path, os.O_DIRECTORY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def identity(path):
    info = path.lstat()
    return [info.st_dev, info.st_ino]


def exchange(left, right):
    """Atomic even on the first switch, when pgdata is a nonempty directory."""
    libc = ctypes.CDLL(None, use_errno=True)
    at_fdcwd, rename_exchange = -100, 2
    if libc.renameat2(at_fdcwd, os.fsencode(left), at_fdcwd, os.fsencode(right), rename_exchange):
        error = ctypes.get_errno()
        raise OSError(error, os.strerror(error))


class Serving:
    def __init__(self, directory, locator, source_data):
        if not all(p.is_absolute() for p in (directory, locator, source_data)):
            raise ValueError("absolute paths required")
        self.directory = directory
        self.locator = locator
        self.source = source_data
        self.selection = locator.parent / "pgdata"
        self.target = directory / "copy/pgdata"
        self.marker = directory / "writes-possible"
        self.record = directory / "serving.json"
        self.hba = directory / "fenced.conf"
        self.env = {k: v for k, v in os.environ.items() if not k.startswith("PG")}
        self.env.update(LC_ALL="C", PGCONNECT_TIMEOUT="5")
        self.location = locator.read_bytes()
        location = json.loads(self.location)
        self.socket = location["Socket"]
        if (not os.path.isabs(self.socket) or "," in self.socket or location["Database"] != "orrery"
                or location["Writer"] != "orrery_writer" or location["Reader"] != "orrery_reader"):
            raise ValueError("unexpected controller location")

    def _save(self, state, **changes):
        state.update(changes)
        with tempfile.NamedTemporaryFile(dir=self.directory, mode="w", delete=False) as stream:
            json.dump(state, stream)
            stream.flush()
            os.fsync(stream.fileno())
        os.replace(stream.name, self.record)
        sync_directory(self.directory)

    def _run(self, *args):
        return subprocess.check_output(args, env=self.env, text=True)

    def _control(self, data, system=None):
        if os.path.lexists(data / "postmaster.pid"):
            raise ValueError("unexpected running cluster")
        fields = dict(line.split(":", 1) for line in self._run("pg_controldata", "-D", data).splitlines()
                      if ":" in line)
        found = fields["Database system identifier"].strip()
        if fields["Database cluster state"].strip() != "shut down" or system and system != found:
            raise ValueError("expected clean shutdown of the observed cluster")
        return found, hashlib.sha256((data / "global/pg_control").read_bytes()).hexdigest()

    def _check_source(self, state, path):
        if (state["source"] != str(self.source) or state["locator"] != str(self.locator)
                or self.locator.read_bytes().hex() != state["location"] or self.location.hex() != state["location"]
                or identity(path) != state["selection"] or identity(path.resolve(strict=True)) != state["data"]):
            raise ValueError("source selection or locator changed")
        if "control" in state and self._control(path, state["store"]["system"])[1] != state["control"]:
            raise ValueError("source control changed")

    def _load(self, *phases):
        state = json.loads(self.record.read_text())
        if state["phase"] not in phases:
            raise ValueError("unexpected serving phase")
        self._check_source(state, self.selection)
        return state

    def _psql(self, role, query):
        return ["psql", "-XAtqw", "-v", "ON_ERROR_STOP=1", "-h", self.socket, "-p", "5432",
                "-U", role, "-d", "orrery", "-c", query]

    def _live(self, data):
        query = """SELECT json_build_object('system', system_identifier::text, 'database', current_database(),
            'schema', version || ' ' || digest, 'data', current_setting('data_directory'),
            'hba', current_setting('hba_file'), 'start', pg_postmaster_start_time(),
            'tcp', current_setting('listen_addresses'), 'socket', current_setting('unix_socket_directories'),
            'writer', EXISTS (SELECT FROM pg_stat_activity WHERE usename='orrery_writer'))
            FROM pg_control_system(), orrery_internal.controller_schema"""
        row = json.loads(self._run(*self._psql("orrery_owner", query)))
        if not data.samefile(row["data"]):
            raise ValueError("unexpected serving directory")
        return row

    def _before_writes(self):
        if os.path.lexists(self.marker):
            raise ValueError("writes possible, forward recovery only")

    def source_store(self):
        self._before_writes()
        if (self.selection.resolve(strict=True) != self.source
                or self.directory.resolve(strict=True).is_relative_to(self.source)):
            raise ValueError("unexpected service selection")
        row = self._live(self.source)
        store = {key: row[key] for key in ("system", "database", "schema")}
        if os.path.lexists(self.record):
            if self._load("observed")["store"] != store:
                raise ValueError("source changed")
        else:
            state = dict(source=str(self.source), locator=str(self.locator), location=self.location.hex(),
                         selection=identity(self.selection), data=identity(self.source), store=store)
            self._check_source(state, self.selection)
            self._save(state, phase="observed")
        return store

    def stopped(self):
        self._before_writes()
        state = self._load("observed", "stopped")
        _, control = self._control(self.source, state["store"]["system"])
        self._save(state, phase="stopped", control=control)

    def _idle(self):
        socket = Path(self.socket) / ".s.PGSQL.5432"
        lock = socket.with_name(socket.name + ".lock")
        if any(os.path.lexists(p) for p in (socket, lock, self.target / "postmaster.pid")):
            raise ValueError("endpoint or target occupied")

    def activate(self, target):
        self._before_writes()
        state = self._load("stopped")
        if target != self.target or target.resolve(strict=True) != target:
            raise ValueError("expected this operation's copy")
        system, digest = self._control(target)
        if ((target.parent / "source-system").read_text().strip() != state["store"]["system"]
                or (target.parent / "verified").read_text().split()[0] != digest):
            raise ValueError("unexpected prepared copy")
        Path(self.socket).mkdir(mode=0o700, exist_ok=True)
        self._idle()
        with self.hba.open("x") as stream:
            stream.write(HBA)
            stream.flush()
            os.fsync(stream.fileno())
        self._save(state, phase="starting", target=identity(target), system=system,
                   image=(target.parent / "image").read_text().split()[0])
        self._start_fenced(state)

    def _start_fenced(self, state):
        options = shlex.join(["-k", self.socket, "-p", "5432", "-c", "listen_addresses=",
                              "-c", f"hba_file={self.hba}"])
        self._run("pg_ctl", "-D", self.target, "-w", "-l", self.directory / "fenced.log", "start", "-o", options)
        self._save(state, phase="running", postmaster=self._fence(state))

    def _fence(self, state):
        row = self._live(self.target)
        if (identity(self.target) != state["target"] or row["system"] != state["system"]
                or row["hba"] != str(self.hba) or self.hba.read_text() != HBA
                or row["tcp"] or row["socket"] != self.socket or row["writer"]):
            raise ValueError("unexpected target or writer fence")
        attempt = subprocess.run(self._psql("orrery_writer", "SELECT 1"), env=self.env,
                                 text=True, capture_output=True)
        if attempt.returncode != 2 or "pg_hba.conf rejects connection" not in attempt.stderr:
            raise ValueError("no live writer rejection")
        pid = (self.target / "postmaster.pid").read_text().splitlines()[0]
        lock = Path(self.socket) / ".s.PGSQL.5432.lock"
        if lock.read_text().splitlines()[0] != pid:
            raise ValueError("unexpected socket owner")
        return [pid, row["start"]]

    def verify_fence(self):
        state = self._load("running")
        if self._fence(state) != state["postmaster"]:
            raise ValueError("postmaster replaced")

    def _stop(self, state, phase):
        self.verify_fence()
        self._run("pg_ctl", "-D", self.target, "-w", "-m", "fast", "stop")
        self._idle()
        _, digest = self._control(self.target, state["system"])
        self._check_source(state, self.selection)
        self._save(state, phase=phase, shutdown=digest)

    def _lost_postmaster(self, state):
        if os.path.lexists(self.target / "postmaster.pid"):
            return False
        self._idle()
        if (self.target.resolve(strict=True) != self.target or identity(self.target) != state["target"]
                or self.hba.is_symlink() or self.hba.read_text() != HBA):
            raise ValueError("changed target or writer fence")
        self._control(self.target, state["system"])
        return True

    def handback(self):
        self._before_writes()
        state = self._load("stopped", "starting", "running", "returned")
        # Before "running" there is no recorded PID/start time to authorize a stop.
        if state["phase"] == "starting" and not self._lost_postmaster(state):
            raise ValueError("unconfirmed temporary postmaster")
        if state["phase"] == "running" and not self._lost_postmaster(state):
            self._stop(state, "returned")
        self._idle()
        self._before_writes()
        self._check_source(state, self.selection)
        if state["phase"] != "returned":
            self._save(state, phase="returned")

    def _commit_marker(self):
        try:
            marker = self.marker.lstat()
        except FileNotFoundError:
            raise ValueError("missing writes-possible marker") from None
        if not stat.S_ISREG(marker.st_mode):
            raise ValueError("invalid writes-possible marker")
        # A recovering executor may have found the marker before handoff's
        # fsync completed. Make the no-handback boundary durable again.
        with self.marker.open("rb") as stream:
            os.fsync(stream.fileno())
        sync_directory(self.directory)

    def _verify_image(self, state, original):
        from cutover import Copy, verify_endpoint
        copy = Copy(original, bytes.fromhex(state["control"]), self.target, state["image"], self.location)
        expected = json.loads((self.directory / "verified").read_text())
        if verify_endpoint(self.locator, copy) != expected:
            raise ValueError("service did not open the verified image")
        return expected

    def recover_fenced(self):
        """Recover only before selection, with both service fences still held."""
        self._commit_marker()
        state = self._load("running")
        if state["store"] != json.loads((self.directory / "stopped").read_text()):
            raise ValueError("unexpected stopped source")
        if self._lost_postmaster(state):
            self._start_fenced(state)
        self.verify_fence()
        self._verify_image(state, self.source)
        self.verify_fence()

    def enable(self):
        self._commit_marker()
        state = json.loads(self.record.read_text())
        if state["phase"] == "running":
            self._stop(state, "selecting")
        if state["phase"] != "selecting" or identity(self.target) != state["target"]:
            raise ValueError("unexpected service target")
        if self._control(self.target, state["system"])[1] != state["shutdown"]:
            raise ValueError("target changed after shutdown")
        self._idle()
        # A crash on either side of the exchange is distinguishable by inode.
        previous = self.selection.with_name("pgdata.before-" + state["system"])
        if identity(self.selection) == state["selection"]:
            self._check_source(state, self.selection)
            if not os.path.lexists(previous):
                previous.symlink_to(self.target)
            if previous.readlink() != self.target:
                raise ValueError("occupied backup path")
            sync_directory(previous.parent)
            exchange(previous, self.selection)
        sync_directory(self.selection.parent)
        self._check_source(state, previous)
        if self.selection.readlink() != self.target:
            raise ValueError("unexpected persistent selection")

    def verify_started(self):
        """Confirm systemd opened the selected storage before releasing services."""
        state = json.loads(self.record.read_text())
        if self.locator.read_bytes().hex() != state["location"]:
            raise ValueError("controller locator changed")
        if os.path.lexists(self.marker):
            if state["phase"] not in ("selecting", "served") or identity(self.target) != state["target"]:
                raise ValueError("unconfirmed serving copy")
            previous = self.selection.with_name("pgdata.before-" + state["system"])
            self._check_source(state, previous)
            if self.selection.readlink() != self.target:
                raise ValueError("unexpected persistent selection")
            if state["phase"] == "selecting":
                # Persist the first full comparison before releasing dependents.
                # A repeated start can already see legitimate controller writes.
                self._save(state, phase="served", served=self._verify_image(state, previous))
            else:
                expected = json.loads((self.directory / "verified").read_text())
                row = self._live(self.target)
                if expected != state["served"] or any(row[k] != value for k, value in expected.items()):
                    raise ValueError("service did not reopen the verified store")
        else:
            if state["phase"] != "returned" or identity(self.selection) != state["selection"]:
                raise ValueError("unconfirmed handback")
            row = self._live(self.source)
            if any(row[k] != value for k, value in state["store"].items()):
                raise ValueError("service did not open the preserved source")

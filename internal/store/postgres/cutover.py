"""Pre-write checks for an independent supervisor holding an exclusive writer fence.

No launch or service privileges here. The supervisor owns the immutable
operation directory, source observation, service selection and writer fence.
"""
from dataclasses import dataclass
import hashlib
import json
import os
from pathlib import Path
import subprocess
from threading import Timer
import time

HERE = Path(__file__).resolve().parent
IMAGE_TIMEOUT = 60


@dataclass(frozen=True)
class Copy:
    source: Path
    control: bytes
    target: Path
    image: str
    location: bytes


def stopped_control(data):
    if (data / "postmaster.pid").exists():
        raise ValueError("source restarted")
    return hashlib.sha256((data / "global/pg_control").read_bytes()).digest()


def prepare(locator, source, stage, source_system):
    """Only accept a fresh copy made in this operation, never an arbitrary stage."""
    control = stopped_control(source)
    location = locator.read_bytes()
    subprocess.run(["bash", HERE / "cutover.sh", source, stage], check=True, stdout=subprocess.DEVNULL)
    if ((stage / "source-system").read_text().strip() != source_system or stopped_control(source) != control
            or not (stage / "verified").is_file()):
        raise ValueError("no completed copy from the observed source")
    return Copy(source, control, (stage / "pgdata").resolve(strict=True), (stage / "image").read_text().split()[0], location)


def verify_endpoint(locator, copy, deadline=None):
    """Read the real service socket while the staged database is still fenced."""
    now = time.time()
    if deadline is None:
        deadline = now + IMAGE_TIMEOUT
    else:
        # Keep half the remaining permit for re-inspection and handback.
        deadline = now + min(IMAGE_TIMEOUT, (deadline - now) / 2)
    if deadline <= time.time():
        raise TimeoutError("serving image read expired")
    if locator.read_bytes() != copy.location or stopped_control(copy.source) != copy.control:
        raise ValueError("controller location or stopped source changed")
    location = json.loads(copy.location)
    socket = location["Socket"]
    if (not os.path.isabs(socket) or "," in socket or location["Database"] != "orrery"
            or location["Reader"] != "orrery_reader" or location["Writer"] != "orrery_writer"):
        raise ValueError("unexpected controller location")
    env = {k: v for k, v in os.environ.items() if not k.startswith("PG")}
    env.update(LC_ALL="C", PGCONNECT_TIMEOUT="5",
               PGOPTIONS="-c default_transaction_read_only=on -c lock_timeout=5s -c statement_timeout=60s")
    argv = ["psql", "-XAtqw", "-v", "ON_ERROR_STOP=1", "-h", socket, "-p", "5432",
            "-d", "orrery", "-U", "orrery_owner"]
    query = """SELECT json_build_object('system', system_identifier::text, 'database', current_database(),
                   'schema', version || ' ' || digest, 'directory', current_setting('data_directory'))
               FROM pg_control_system(), orrery_internal.controller_schema"""
    # One connection for endpoint identity and all rows. Never save data.
    with subprocess.Popen([*argv, "-c", query, "-f", HERE / "fingerprint.sql"],
                          env=env, stdout=subprocess.PIPE) as reader:
        # Server timeouts cannot bound a stalled socket or the sum of all COPYs.
        expired = False

        def expire():
            nonlocal expired
            expired = True
            reader.kill()

        timer = Timer(deadline - time.time(), expire)
        timer.start()
        try:
            header = reader.stdout.readline()
            digest = hashlib.sha256()
            for block in iter(lambda: reader.stdout.read(65536), b""):
                digest.update(block)
            status = reader.wait()
        finally:
            timer.cancel()
            timer.join()
        if expired or time.time() >= deadline:
            raise TimeoutError("serving image read timed out")
        if status != 0 or digest.hexdigest() != copy.image:
            raise ValueError("serving database differs from the verified copy")
        identity = json.loads(header)
    directory = identity.pop("directory")
    if not copy.target.samefile(directory) or locator.read_bytes() != copy.location:
        raise ValueError("serving directory differs from the verified copy")
    return identity


def handoff(marker, verify, enable, handback):
    """Called under the supervisor's operation lock with all writers fenced.

    Only the pre-write verifier can request a handback. A lost reply from
    enable, a crash, or a failed fsync must never trigger an automatic revert.
    """
    try:
        marker.lstat()
    except FileNotFoundError:
        pass
    else:
        raise FileExistsError(marker)
    try:
        result = verify()
    except Exception:
        handback()
        raise
    with marker.open("xb") as stream:
        os.fsync(stream.fileno())
    directory = os.open(marker.parent, os.O_DIRECTORY)
    try:
        os.fsync(directory)
    finally:
        os.close(directory)
    enable()
    return result

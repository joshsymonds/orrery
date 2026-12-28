"""Standing coordinated executor. Run by the project account outside the Shipper."""
from contextlib import contextmanager
import fcntl
import hashlib
import json
import os
from pathlib import Path
import runpy
import socket
import subprocess
import sys
import tempfile
import time

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[2]
SITE = runpy.run_path(str(ROOT / ".orrery/helpers/fleet/orrery-site"))
sys.path.insert(0, str(HERE))
import coordinated
HOSTS = ("vermissian", "ultraviolet")
STATE = Path(SITE["STATE"]) / "joint"
ETC = Path("/etc/orrery-shipping")
COMMAND = str(ETC / "orrery-joint")
PG = "orrery-postgres.service"


def require(ok, message):
    if not ok:
        raise ValueError(message)


def key(rollout):
    return hashlib.sha256(rollout.encode()).hexdigest()


def plan_for(ops):
    require(len(ops) >= 2, "expected a watched controller and its nodes")
    *nodes, controller = ops
    hosts = tuple(o["host"] for o in ops)
    refs = [dict(host=o["host"], operation=o["id"]) for o in nodes]
    require((hosts[0], hosts[-1]) == HOSTS and len(set(hosts)) == len(hosts)
            and set(hosts) <= SITE["inventory"]()["hosts"].keys()
            and all(o["rollout"] == controller["rollout"] and o["package"] == controller["package"]
                    and not o.get("after") for o in nodes)
            and controller.get("after") == refs
            and controller.get("watch", {}).get("host") == hosts[0] and controller["watch"].get("id")
            and all(not o.get("restore") and not o.get("supervised") and o["previous"] != o["desired"] for o in ops),
            "expected prepared nodes and watched controller for one rollout")
    pkg = controller["package"]
    return SITE["expectations"](controller["rollout"], pkg["revision"], pkg["path"], pkg["narHash"], *hosts)


def read(path):
    return json.loads(path.read_text())


def freeze(path, data):
    # Publish only complete, synced records. An existing identity never changes.
    with tempfile.TemporaryDirectory(dir=path.parent) as tmp:
        staged = Path(tmp) / "record"
        SITE["write"](staged, data)
        try:
            os.link(staged, path)
        except FileExistsError:
            require(read(path) == data, "operation changed")
    fd = os.open(path.parent, os.O_DIRECTORY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


class Executor:
    def __init__(self, directory, ops, database):
        self.directory, self.ops, self.db = directory, ops, database
        self.plan = plan_for(ops)
        self.hosts = tuple(o["host"] for o in ops)
        self.deadline = min(min(o["deadline"], o["permit"]["expires"]) for o in ops) / 1000
        self.source_data = Path(self.plan["store"]).parent / "pgdata"

    def call(self, host, verb):
        op = self.ops[self.hosts.index(host)]
        shell = self.plan["hosts"][host].get("shell", [])
        with (self.directory/"dispatch").open("a+") as stream:
            fcntl.flock(stream, fcntl.LOCK_EX | fcntl.LOCK_NB)
            stream.truncate(0)
            json.dump([os.getpid(), verb, op], stream)
            stream.flush()
            # Cancellation is safe even after expiry. A timeout leaves the
            # journal intact and releases the live dispatch attestation.
            remaining = 30 if verb == "cancel" else self.deadline - time.time()
            require(remaining > 0, "expired joint dispatch")
            # A stalled read must leave time to re-inspect and hand back
            # under the original authority. Never extend a permit on retry.
            if verb in ("inspect", "check"):
                remaining = min(30, remaining / 2)
            subprocess.run([*shell, COMMAND, "host", verb], input=json.dumps(op), text=True, check=True,
                           timeout=remaining)

    def each(self, verb, hosts=None):
        for host in self.hosts if hosts is None else hosts:
            self.call(host, verb)

    @contextmanager
    def reserve(self, plan, deadline):
        require(time.time() < deadline, "expired joint operation")
        self.source_store = self.db.source_store()
        freeze(self.directory / "reserving", True)
        try:
            self.each("reserve")
            yield self
        except Exception:
            if not os.path.lexists(self.directory / "fencing"):
                self.cancel()
            raise

    def cancel(self):
        require(not os.path.lexists(self.directory / "writes-possible")
                and not os.path.lexists(self.directory / "fencing"), "cannot cancel after fence intent")
        # A lost or refused second reserve must not strand the first host.
        # Settle the watched controller last. Both calls require a matching
        # cancelled receipt or confirmed absence under the host's command lock.
        self.each("cancel")
        freeze(self.directory / "cancelled", self.ops)

    def service(self, verb):
        for host in self.hosts:
            self.each("check")
            if verb == "fence":
                freeze(self.directory / "fencing", True)
            self.call(host, verb)

    def fence_and_stop(self):
        self.service("fence")
        self.db.stopped()
        freeze(self.directory / "stopped", self.source_store)

    def activate_fenced(self, target):
        # The copy can outlive a permit, the watch, or a service fence.
        self.each("inspect")
        self.service("activate")
        self.each("inspect")
        self.each("check")
        self.db.activate(target)

    def recheck_watch_and_permits(self, *, selecting=False):
        self.each("inspect")
        self.each("check")
        if not selecting:
            self.db.verify_fence()

    def record_verified(self, target):
        self.recheck_watch_and_permits()
        require(time.time() < self.deadline, "expired after verification")
        freeze(self.directory / "verified", target)

    def enable(self, *, selecting=False):
        require((self.directory / "writes-possible").is_file(), "no durable commit decision")
        self.each("commit")
        self.recheck_watch_and_permits(selecting=selecting)
        require(time.time() < self.deadline, "expired before writer enable")
        self.db.enable()
        freeze(self.directory/"selected", read(self.directory/"verified"))
        self.start_selected()

    def start_selected(self):
        self.service("start")
        freeze(self.directory/"started", True)

    def resume_committed(self):
        root = self.directory
        require((root/"verified").is_file(), "repair forward")
        target = read(root/"verified")
        if os.path.lexists(root/"started") or os.path.lexists(root/"passed"):
            require((root/"started").is_file() and read(root/"started") is True
                    and (root/"passed").is_file() and read(root/"passed") == target
                    and read(root/"selected") == target, "repair forward")
            self.finish()
            return
        if os.path.lexists(root/"selected"):
            require(read(root/"selected") == target, "repair forward")
            self.start_selected()
        else:
            # The serving journal distinguishes a stopped target on either
            # side of the exchange from a lost temporary postmaster.
            require((root/"fencing").is_file() and (root/"stopped").is_file()
                    and time.time() < self.deadline, "repair forward")
            self.each("inspect")
            self.each("check")
            selecting = read(self.db.record)["phase"] == "selecting"
            if not selecting:
                self.db.recover_fenced()
                self.recheck_watch_and_permits()
            require(time.time() < self.deadline, "expired during recovery")
            self.enable(selecting=selecting)
        coordinated.check(root/"joint", self.plan, "controller", target, self.deadline)
        self.follow_originals(root/"joint", target)

    def handback_if_fenced(self):
        require(not os.path.lexists(self.directory / "writes-possible"), "repair forward")
        if not os.path.lexists(self.directory / "fencing"):
            return  # reserve() cancels before the first fence intent
        require((self.directory / "stopped").is_file(), "unproven stop; inspect before recovery")
        # Once either service may have started, never replay database handback
        # or require the released units to be fenced again.
        if not (self.directory/"reverted").is_file():
            self.each("inspect")
            self.db.handback()
            freeze(self.directory/"handback", True)
            self.each("handback", reversed(self.hosts))
            freeze(self.directory/"reverted", True)
        if not (self.directory/"restarted").is_file():
            self.service("start")
            freeze(self.directory/"restarted", True)
        self.each("return")
        freeze(self.directory / "returned", True)

    def follow_originals(self, records, target):
        # This supervisor is independent of both Shipper and controller.
        coordinated.check(records, self.plan, "follow", target, self.deadline)
        freeze(self.directory/"passed", target)
        self.finish()

    def finish(self):
        self.each("finish")
        freeze(self.directory / "finished", True)

    def run(self):
        root = self.directory
        with (root / "lock").open("a") as lock:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
            if any((root / name).exists() for name in ("finished", "returned", "cancelled")):
                return
            if os.path.lexists(root/"writes-possible"):
                self.resume_committed()
                return
            if (root / "reserving").exists() or (root / "joint").exists():
                # Never cancel an older operation lacking intent records.
                if (root / "reserving").is_file() and not os.path.lexists(root / "fencing"):
                    self.cancel()
                else:
                    require((root / "fencing").is_file(), "missing fence intent")
                    self.handback_if_fenced()
                return
            coordinated.coordinate(self, self.plan, root, self.deadline)


def systemctl(*args):
    return subprocess.check_output(["systemctl", "--user", *args], text=True).strip()


def has_condition(unit, path):
    def bus(verb, target, interface, *args):
        data = subprocess.check_output(["busctl", "--user", "--json=short", verb, "org.freedesktop.systemd1",
                                        target, "org.freedesktop.systemd1." + interface, *args])
        return json.loads(data)["data"]

    obj, = bus("call", "/org/freedesktop/systemd1", "Manager", "GetUnit", "s", unit)
    checks = bus("get-property", obj, "Unit", "Conditions")
    return any(row[:4] == ["ConditionPathExists", False, False, str(path)] for row in checks)


class Fence:
    """Persistent unit conditions survive daemon-reload and a system activation."""
    def __init__(self, host, directory):
        self.directory = directory
        self.units = [s["name"] + ".service" for s in SITE["inventory"]()["hosts"][host]["services"]]
        if host == HOSTS[-1]:
            self.units.insert(0, PG)
        self.paths = [Path.home()/".config/systemd/user"/(u+".d")/"90-orrery-joint.conf" for u in self.units]
        self.condition = f"[Unit]\nConditionPathExists={directory}/never-start\n"

    def stop(self, check):
        for path in self.paths:
            check()
            path.parent.mkdir(mode=0o700, exist_ok=True, parents=True)
            with path.open("x") as stream:
                stream.write(self.condition)
                stream.flush()
                os.fsync(stream.fileno())
            fd = os.open(path.parent, os.O_DIRECTORY)
            try:
                os.fsync(fd)
            finally:
                os.close(fd)
        systemctl("daemon-reload")
        # Stop writers first, then their database. Leave holder scopes alone.
        for unit in reversed(self.units):
            check()
            systemctl("stop", unit)
        freeze(self.directory/"boot", Path("/proc/sys/kernel/random/boot_id").read_text())
        self.inspect()

    def inspect(self, restarting=False):
        require(read(self.directory/"boot") == Path("/proc/sys/kernel/random/boot_id").read_text()
                and not os.path.lexists(self.directory/"never-start"), "lost service fence")
        for unit, path in zip(self.units, self.paths):
            if restarting and not os.path.lexists(path):
                require(read(self.directory/("release-" + unit)) == self.condition, "missing release intent")
                continue
            properties = dict(line.split("=", 1) for line in systemctl(
                "show", "-p", "DropInPaths,ActiveState,MainPID", unit).splitlines())
            require(path.read_text() == self.condition and str(path) in properties["DropInPaths"].split()
                    and has_condition(unit, self.directory/"never-start")
                    and properties["ActiveState"] == "inactive" and properties["MainPID"] == "0",
                    f"cannot prove {unit} fenced")

    def start(self, check, verified):
        self.inspect(restarting=True)
        for unit, path in zip(self.units, self.paths):
            check()
            if os.path.lexists(path):
                freeze(self.directory/("release-" + unit), self.condition)
                require(path.read_text() == self.condition, "service fence changed")
                path.unlink()
            systemctl("daemon-reload")
            check()
            # start is idempotent for an already running unit. Always verify
            # PostgreSQL again before continuing to the dependent services.
            systemctl("start", unit)
            require(systemctl("is-active", unit) == "active", f"{unit} did not start")
            if unit == PG:
                verified()


def attest(verb, op, guard=False):
    # Every step, including service release and the supervisor guard, must
    # belong to the currently running independent controller-side service.
    require(socket.gethostname() == HOSTS[-1], "wrong executor")
    name = key(op["rollout"])
    directory = STATE / name
    if guard and verb == "cancelled":
        ops = read(directory/"operations")
        require(op == ops[-1] and read(directory/"cancelled") == ops and not os.path.lexists(directory/"fencing")
                and not os.path.lexists(directory/"writes-possible"), "unconfirmed paired cancellation")
        return
    with (directory/"dispatch").open() as stream:
        try:
            fcntl.flock(stream, fcntl.LOCK_SH | fcntl.LOCK_NB)
        except BlockingIOError:
            pid, active, expected = json.load(stream)
        else:
            raise ValueError("no active dispatch")
    unit = "orrery-joint-" + name + ".service"
    checking = guard and verb == "check" and active in ("fence", "start")
    ops = read(directory/"operations")
    paired_check = checking and expected in ops[:-1] and op == ops[-1]
    require(pid > 0 and (active == verb or checking) and (op == expected or paired_check) and op in ops
            and systemctl("show", "-p", "MainPID", "--value", unit) == str(pid), "stale dispatch")
    if checking and op in ops[:-1]:
        # The node has no watch of its own. Its per-unit guard must also
        # check the controller's watch and permits during this dispatch.
        fleet_step("check", ops[-1], STATE / ("host-" + name))
    if verb == "cancel":
        require(read(directory/"reserving") and not os.path.lexists(directory/"fencing")
                and not os.path.lexists(directory/"writes-possible"), "unsafe cancellation")
    if verb in ("commit", "finish", "handback", "start", "return"):
        committed = os.path.lexists(directory/"writes-possible")
        if committed:
            require(verb not in ("handback", "return") and (directory/"verified").is_file(), "repair forward")
            if verb == "finish":
                require(read(directory/"passed") == read(directory/"verified"), "missing paired proof")
        else:
            require(verb in ("handback", "start", "return") and read(directory/"handback"), "missing handback proof")


def host_step(verb, op, guard=False):
    host = socket.gethostname()
    if guard and verb == "cancelled":
        require(host == HOSTS[0] and op["host"] == HOSTS[-1] and op["watch"]["host"] == host, "wrong watch")
        subprocess.run([*SITE["SSH"], HOSTS[-1], COMMAND, "attest", verb, "guard"],
                       input=json.dumps(op), text=True, check=True)
        return
    require(host in SITE["inventory"]()["hosts"] and op["host"] == host, "wrong site")
    if host == HOSTS[-1]:
        attest(verb, op, guard)
    else:
        require(verb in ("reserve", "cancel", "fence", "check", "inspect", "activate", "commit", "start",
                         "handback", "return", "finish"),
                "bad phase")
        subprocess.run([*SITE["SSH"], HOSTS[-1], COMMAND, "attest", verb, "guard" if guard else "host"],
                       input=json.dumps(op), text=True, check=True)
    local = STATE / ("host-" + key(op["rollout"]))
    if verb in ("reserve", "cancel") and not guard:
        local.mkdir(mode=0o700, exist_ok=True)
        freeze(local/"operation", op)
    require(read(local/"operation") == op, "changed host request")
    fence = Fence(host, local)
    if guard:
        if verb in ("activate", "commit", "handback"):
            fence.inspect()
        if verb == "cancel":
            require(not os.path.lexists(local/"boot") and not any(map(os.path.lexists, fence.paths)),
                    "cannot release fenced host")
        if verb == "return":
            require(read(local/"phase") == "started", "restart not verified")
        return
    with (local/"host.lock").open("a") as stream:
        fcntl.flock(stream, fcntl.LOCK_EX | fcntl.LOCK_NB)
        def check():
            fleet_step("check", op, local)

        if verb == "fence":
            require(read(local/"phase") == "reserved", "no active joint reservation")
            check()
            fence.stop(check)
        elif verb == "inspect":
            fence.inspect()
        elif verb == "start":
            require(read(local/"phase") in ("committed", "reverted", "started"), "no service release")
            fence.start(check, lambda: database(STATE / key(op["rollout"])).verify_started())
            SITE["write"](local/"phase", "started")
        else:
            fleet_step(verb, op, local)


def fleet_step(verb, op, local):
    expected = {"reserve": "reserved", "cancel": "cancelled", "activate": "activated", "commit": "committed",
                "handback": "reverted", "return": "returned", "finish": "finished"}
    require(verb in expected or verb == "check", "unknown joint action")
    if verb in ("finish", "return"):
        require(read(local/"phase") in ("started", expected[verb]), "services have not started")
    fleet = ["sudo", "-n", str(ETC/"orrery-fleet"), "--config", str(ETC/"fleet.json"),
             "--host", op["host"], "joint-" + verb]
    if verb != "reserve":
        fleet.append(op["id"])
    receipt = json.loads(subprocess.check_output(fleet, input=json.dumps(op) if verb == "reserve" else "",
                                                 text=True))
    if verb == "cancel" and receipt["phase"] == "absent":
        require(receipt["operation"]["id"] == op["id"], "wrong absent operation")
        return
    require(receipt["operation"] == op, "wrong operation receipt")
    if verb in expected:
        require(receipt["phase"] == expected[verb], "wrong operation phase")
        SITE["write"](local/"phase", receipt["phase"])


def database(directory):
    sys.path.insert(0, str(ROOT/"internal/store/postgres"))
    from serving import Serving
    store = Path(SITE["HOME"])/".local/state/orrery/orrery.db"
    return Serving(directory, Path(str(store)+".postgres"), store.parent/"pgdata")


def main(action, *args):
    os.umask(0o077)
    os.environ.update(XDG_RUNTIME_DIR="/run/user/" + str(os.getuid()))
    STATE.mkdir(mode=0o700, exist_ok=True)
    if action == "attest":
        attest(args[0], json.load(sys.stdin), args[1] == "guard")
        return
    if action in ("host", "guard"):
        host_step(args[0].removeprefix("joint-"), json.load(sys.stdin), action == "guard")
        return
    require(socket.gethostname() == HOSTS[-1], "must start on the controller host")
    if action == "submit":
        ops = json.load(sys.stdin)
        rollout = plan_for(ops)["operation"]
        directory = STATE / key(rollout)
        directory.mkdir(mode=0o700)
        freeze(directory/"operations", ops)
        unit = "orrery-joint-" + key(rollout)
        subprocess.run(["systemd-run", "--user", "--unit=" + unit, "--property=Restart=on-failure",
                        "--property=RemainAfterExit=yes", COMMAND, "run", key(rollout)], check=True)
        print(unit)
        return
    require(action == "run" and len(args) == 1 and len(args[0]) == 64 and args[0].isalnum(), "invalid action")
    directory = STATE / args[0]
    ops = read(directory/"operations")
    require(key(plan_for(ops)["operation"]) == directory.name, "wrong rollout")
    db = database(directory)
    with (STATE/"controller.lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        Executor(directory, ops, db).run()


if __name__ == "__main__":
    main(*sys.argv[1:])

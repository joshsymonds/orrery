"""One-shot Linux host handoff from v0.107.0. See README.md for the required fence."""

import argparse
import ctypes
import fcntl
import filecmp
import json
import os
from pathlib import Path
import re
import shutil
import socket
import stat
import struct
import sys
import tempfile


# Never traverse PostgreSQL, backups, build caches or unrecognized state.
COPY = {"archive.jsonl", "push.json", "notices.jsonl", "ledger.db", "ledger.db-wal",
        "ledger.db-shm", "ledger.db-journal", "traces", "tabs", "fleet", "delivery"}
HOMES = {"codex-home", "agy-home", "muse-home"}
SESSION = re.compile(r"[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}")


def require(ok, message):
    if not ok:
        raise ValueError(message)


def present(path):
    return os.path.lexists(path)


def directory(path, private=False):
    info = path.lstat()
    require(stat.S_ISDIR(info.st_mode) and info.st_uid == os.getuid()
            and not info.st_mode & 0o022 and (not private or stat.S_IMODE(info.st_mode) == 0o700),
            f"unsafe directory {path}")
    return [info.st_dev, info.st_ino]


def regular(path):
    info = path.lstat()
    require(stat.S_ISREG(info.st_mode) and info.st_uid == os.getuid(), f"unsafe file {path}")
    return info


def locked(path):
    regular(path)
    with path.open("rb") as stream:
        try:
            fcntl.flock(stream, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            return True
    return False


def process(pid):
    require(isinstance(pid, int) and pid > 0, "invalid pid")
    try:
        fields = Path(f"/proc/{pid}/stat").read_bytes().rsplit(b") ", 1)[1].split()
    except (FileNotFoundError, ProcessLookupError):
        return None
    if fields[0] in (b"Z", b"X"):
        return None
    return [pid, int(fields[19]), int(fields[1])]


def record(path):
    """v2 Pids and Exit are flat protobufs despite their .json names."""
    regular(path)
    data = path.read_bytes()
    pos = 0

    def varint():
        nonlocal pos
        value = 0
        for shift in range(0, 64, 7):
            require(pos < len(data), f"short record {path}")
            byte = data[pos]
            pos += 1
            value |= (byte & 127) << shift
            if byte < 128:
                return value
        raise ValueError(f"bad varint in {path}")

    fields = {}
    while pos < len(data):
        number, kind = divmod(varint(), 8)
        require(number and number not in fields and kind in (0, 2), f"bad record {path}")
        value = varint()
        if kind == 2:
            require(pos + value <= len(data), f"short field in {path}")
            fields[number] = data[pos:pos+value]
            pos += value
        else:
            fields[number] = value
    return fields


def hello(path, session):
    # Both lengths fit one byte for every valid session name. Never attach,
    # send a write or ack, or displace an existing controller.
    with socket.socket(socket.AF_UNIX) as peer:
        peer.settimeout(3)
        peer.connect(str(path))
        pid, uid, _ = struct.unpack("iII", peer.getsockopt(socket.SOL_SOCKET, socket.SO_PEERCRED, 12))
        require(uid == os.getuid(), f"wrong holder user at {path}")
        peer.sendall(b"\x04\x0a\x02\x08\x02")
        n = len(session)
        expected = bytes([n+6, 10, n+4, 8, 2, 18, n]) + session.encode()
        with peer.makefile("rb") as stream:
            require(stream.read(len(expected)) == expected, f"wrong holder session or version at {path}")
        return pid


def holder(path):
    directory(path, private=True)
    sock = path / "holder.sock"
    require(SESSION.fullmatch(path.name) and len(os.fsencode(sock)) < 108, f"bad session path {path}")
    wire = path / "wire"
    regular(wire)
    require(wire.read_bytes() == b"2", f"unsupported wire in {path}")
    lock = path / "holder.lock"
    info = regular(lock)
    result: dict = dict(lock=[info.st_dev, info.st_ino])
    nonce = path / "scope.nonce"
    if present(nonce):
        regular(nonce)
        require(re.fullmatch(rb"[0-9a-f]{16}", nonce.read_bytes()), f"invalid scope nonce in {path}")
        result["nonce"] = nonce.read_text()

    if locked(lock):
        require(not present(path / "exit.json") and stat.S_ISSOCK(sock.lstat().st_mode),
                f"holder transitioning in {path}, retry after exit")
        pids = record(path / "holder.json")
        pid = hello(sock, path.name)
        parent, child = process(pid), process(pids[3])
        if not parent or not child:
            raise ValueError(f"holder or child gone in {path}")
        require(child[2] == pid and pid == pids[1]
                and str(parent[1]).encode() == pids[2] and str(child[1]).encode() == pids[4],
                f"holder or child changed in {path}")
        result.update(holder=parent[:2], child=child[:2])
    else:
        require(present(path / "exit.json"), f"unlocked holder without exit in {path}")
        result["exit"] = True

    for entry in path.iterdir():
        if entry == sock:
            require(stat.S_ISSOCK(entry.lstat().st_mode), f"unexpected socket entry in {path}")
        else:
            regular(entry)
    segments = sorted(path.glob("stdout-*"))
    require(segments, f"no spool in {path}")
    for segment in segments:
        require(re.fullmatch(r"stdout-[0-9]{20}", segment.name), f"bad segment {segment}")
        start = int(segment.name[7:])
        require(start == result.get("end", start), f"spool gap at {segment}")
        result.setdefault("start", start)
        result["end"] = start + regular(segment).st_size
    if result.get("exit"):
        exit_record = record(path / "exit.json")
        require(exit_record.get(1) in (b"exited", b"stopped") and exit_record.get(4, 0) == result["end"],
                f"invalid exit or truncated spool in {path}")
    return result


def offline(state, runtime):
    for root in (state, runtime):
        if not present(root):
            continue
        directory(root)
        for name in ("orreryd.sock", "vadad.sock", "sessions.sock", "notices.sock"):
            path = root / name
            if present(path):
                require(stat.S_ISSOCK(path.lstat().st_mode), f"unexpected endpoint {path}")
                with socket.socket(socket.AF_UNIX) as client:
                    client.settimeout(1)
                    try:
                        client.connect(str(path))
                    except ConnectionRefusedError:
                        continue
                    raise ValueError(f"service still listening at {path}")


def quiescent(state):
    worktrees = state / "step-worktrees"
    if present(worktrees):
        directory(worktrees)
        require(not any(worktrees.iterdir()), f"settle registered steps in {worktrees}")
    root = state / "delivery"
    if present(root):
        directory(root)
    for part in ("", "incoming/delivery"):
        commands = root / part / "commands"
        if not present(commands):
            continue
        directory(commands)
        for job in commands.iterdir():
            directory(job)
            for name in ("lock", "stage.lock"):
                lock = job / name
                require(not present(lock) or not locked(lock), f"command lease held at {lock}")
            if present(job / "request") or present(job / "accepted"):
                require(present(job / "receipt"), f"unsettled command at {job}")
                regular(job / "receipt")


def copy_item(src, dst):
    # Preserve external login and managed config links without reading through
    # them. Never turn a link to an old tree into a permanent dependency.
    if src.is_symlink():
        link = os.readlink(src)
        require(os.path.isabs(link) and "orrery" not in Path(link).parts,
                f"reprovision link {src} explicitly")
        dst.symlink_to(link)
    elif src.is_dir():
        directory(src)
        dst.mkdir(mode=0o700)
        for entry in src.iterdir():
            copy_item(entry, dst / entry.name)
        sync(dst)
    else:
        regular(src)
        with src.open("rb") as reader, dst.open("xb") as writer:
            shutil.copyfileobj(reader, writer)
            writer.flush()
            os.fchmod(writer.fileno(), stat.S_IMODE(src.stat().st_mode) & 0o777)
            os.fsync(writer.fileno())


def verify_copy(src, dst):
    if src.is_symlink():
        require(os.readlink(src) == os.readlink(dst), f"changed link {dst}")
    elif src.is_dir():
        directory(src)
        directory(dst)
        require(set(os.listdir(src)) == set(os.listdir(dst)), f"changed entries in {dst}")
        for entry in src.iterdir():
            verify_copy(entry, dst / entry.name)
    else:
        before, after = regular(src), regular(dst)
        require(before.st_mode & 0o777 == after.st_mode & 0o777 and before.st_size == after.st_size
                and not os.path.samestat(before, after) and filecmp.cmp(src, dst, shallow=False),
                f"changed file {dst}")


def sync(path):
    fd = os.open(path, os.O_DIRECTORY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def exchange(left, right):
    # Linux renameat2(RENAME_EXCHANGE). A two-rename fallback can kill the
    # child in holder.watchDir and can lose a concurrent exit record.
    libc = ctypes.CDLL(None, use_errno=True)
    if libc.renameat2(-100, os.fsencode(left), -100, os.fsencode(right), 2):
        error = ctypes.get_errno()
        raise OSError(error, os.strerror(error), str(left))
    sync(left.parent)
    sync(right.parent)


class Transfer:
    def __init__(self, state_home, config_home, runtime_dir):
        parents = (state_home, config_home, runtime_dir)
        for root in parents:
            require(root.is_absolute() and root.resolve(strict=True) == root, f"use physical paths for {root}")
            directory(root)
        paths = [p / name for p in parents for name in ("orrery", "vada")]
        require(len(set(paths)) == 6 and not any(a in b.parents for a in paths for b in paths),
                "overlapping roots")
        self.old, self.new, self.config, self.new_config, self.run, self.new_run = paths
        self.journal = state_home / ".vada-handoff"
        self.roots = [str(p) for p in parents]

    def plan(self, managed):
        directory(self.old)
        offline(self.old, self.run)
        for root in (self.new, self.new_run, self.new_config):
            if root == self.new_config and managed:
                directory(root)
            else:
                require(not present(root), f"destination exists at {root}")
        require(not present(self.journal), f"prior transfer at {self.journal}")
        if not managed and present(self.config):
            directory(self.config)
        quiescent(self.old)
        holders = self.old / "holders"
        sessions = {}
        if present(holders):
            directory(holders)
            for path in sorted(holders.iterdir()):
                sessions[path.name] = holder(path)
        available = {p.name for p in self.old.iterdir()}
        move = ["holders/" + name for name, item in sessions.items() if "holder" in item]
        homes = sorted(available & HOMES)
        for name in homes:
            directory(self.old / name, private=True)
        if move:
            move.extend(homes)
        for name in move:
            require((self.old / name).stat().st_dev == self.new.parent.stat().st_dev,
                    f"live directory on a different filesystem at {name}")
        copies = sorted((available & (COPY | HOMES)) - set(move))
        for name in copies:
            require(not (self.old / name).is_symlink(), f"unexpected state link at {name}")
        return dict(roots=self.roots, managed=managed, sessions=sessions, copy=copies,
                    config=managed or present(self.config),
                    retained=sorted(available - COPY - HOMES - {"holders"}),
                    move={name: directory(self.old / name) for name in move})

    def save(self, data, phase):
        data["phase"] = phase
        with tempfile.NamedTemporaryFile("w", dir=self.journal, delete=False) as stream:
            json.dump(data, stream)
            stream.flush()
            os.fsync(stream.fileno())
        os.replace(stream.name, self.journal / "receipt")
        sync(self.journal)

    def apply(self, data):
        self.journal.mkdir(mode=0o700)
        sync(self.journal.parent)
        self.save(data, "copying")
        self.new.mkdir(mode=0o700)
        self.new_run.mkdir(mode=0o700)
        if not data["managed"] and data["config"]:
            copy_item(self.config, self.new_config)
            verify_copy(self.config, self.new_config)
        for name in data["copy"]:
            copy_item(self.old / name, self.new / name)
        (self.new / "holders").mkdir(mode=0o700)
        for name, item in data["sessions"].items():
            if "exit" in item:
                src, dst = self.old / "holders" / name, self.new / "holders" / name
                dst.mkdir(mode=0o700)
                for entry in src.iterdir():
                    if entry.name != "holder.sock":
                        copy_item(entry, dst / entry.name)
                sync(dst)
        for root in (self.new / "holders", self.new, self.new.parent, self.new_run.parent, self.new_config.parent):
            sync(root)
        data["target"] = directory(self.new)
        self.save(data, "moving")
        for name, identity in data["move"].items():
            src, dst = self.old / name, self.new / name
            require(directory(src) == identity, f"source changed at {src}")
            dst.symlink_to(dst)
            exchange(src, dst)
        self.verify(data)
        self.save(data, "ready")

    def verify(self, data):
        require(directory(self.new) == data["target"], "changed destination")
        directory(self.new_run, private=True)
        if data["sessions"]:
            directory(self.old / "holders")
        if data["config"]:
            directory(self.new_config)
            if not data["managed"]:
                verify_copy(self.config, self.new_config)
        for name in data["copy"]:
            verify_copy(self.old / name, self.new / name)
        directory(self.new / "holders")
        offline(self.new, self.new_run)
        offline(self.old, self.run)
        for name, identity in data["move"].items():
            src, dst = self.old / name, self.new / name
            require(os.readlink(src) == str(dst) and directory(dst) == identity, f"changed handoff at {src}")
        sessions = {p.name: holder(p) for p in (self.new / "holders").iterdir()}
        require(sessions.keys() == data["sessions"].keys(), "session set changed")
        for name, before in data["sessions"].items():
            now = sessions[name]
            require(now["start"] == before["start"] and now["end"] >= before["end"]
                    and now.get("nonce") == before.get("nonce"), f"spool or scope changed for {name}")
            if "holder" in before:
                require(now["lock"] == before["lock"] and ("exit" in now or
                        (now["holder"], now["child"]) == (before["holder"], before["child"])),
                        f"holder changed for {name}")
            else:
                require("exit" in now and now["end"] == before["end"], f"ended session changed for {name}")
                for entry in (self.old / "holders" / name).iterdir():
                    if entry.name != "holder.sock":
                        verify_copy(entry, self.new / "holders" / name / entry.name)
        return sessions

    def rollback(self, data):
        offline(self.old, self.run)
        offline(self.new, self.new_run)
        directory(self.old)
        if data["sessions"]:
            directory(self.old / "holders")
        if data["phase"] != "copying":
            require(directory(self.new) == data["target"], "changed destination")
            directory(self.new / "holders")
            for name, identity in reversed(data["move"].items()):
                src, dst = self.old / name, self.new / name
                if src.is_symlink():
                    require(os.readlink(src) == str(dst) and directory(dst) == identity,
                            f"changed handoff at {src}")
                    exchange(src, dst)
                require(directory(src) == identity, f"changed original at {src}")
                if present(dst):
                    require(os.readlink(dst) == str(dst), f"unexpected entry at {dst}")
                    dst.unlink()
                    sync(dst.parent)
        self.save(data, "returned")

    def finish(self, data):
        directory(self.old)
        if data["sessions"]:
            directory(self.old / "holders")
        for name, session in data["sessions"].items():
            if "holder" in session:
                lock = self.new / "holders" / name / "holder.lock"
                if present(lock):
                    info = regular(lock)
                    require([info.st_dev, info.st_ino] != session["lock"] or not locked(lock),
                            f"original lock still live for {name}")
                for key in ("holder", "child"):
                    pid, start = session[key]
                    current = process(pid)
                    require(not current or current[1] != start, f"original {key} still live for {name}")
        for name in data["move"]:
            src, dst = self.old / name, self.new / name
            if present(src):
                require(os.readlink(src) == str(dst), f"changed handoff at {src}")
                src.unlink()
                sync(src.parent)
        self.save(data, "finished")


def main():
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument("action", choices=("plan", "apply", "verify", "rollback", "seal", "finish"))
    for key in ("state-home", "config-home", "runtime-dir"):
        parser.add_argument("--" + key, type=Path, required=True)
    parser.add_argument("--managed-config", action="store_true", help="use already provisioned Vada config")
    parser.add_argument("--fenced", action="store_true", help="attest all non-holder writers and restarts fenced")
    parser.add_argument("--preserve-live", action="store_true",
                        help="allow temporary links for inventoried holders until finish")
    parser.add_argument("--drained", action="store_true", help="attest original scopes and home users gone")
    args = parser.parse_args()
    os.umask(0o077)
    transfer = Transfer(args.state_home, args.config_home, args.runtime_dir)
    fd = os.open(args.state_home, os.O_DIRECTORY)
    fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
    action = args.action
    require(action in ("plan", "verify", "finish") or args.fenced, "requires --fenced")
    if action in ("plan", "apply"):
        data = transfer.plan(args.managed_config)
        if action == "apply":
            require(not data["move"] or args.preserve_live,
                    "live holders require temporary paths, wait for them to drain")
            transfer.apply(data)
    else:
        directory(transfer.journal, private=True)
        receipt = transfer.journal / "receipt"
        regular(receipt)
        data = json.loads(receipt.read_bytes())
        require(data["roots"] == transfer.roots, "different roots")
        require(all(SESSION.fullmatch(name) for name in data["sessions"])
                and set(data["move"]) <= (HOMES | {"holders/" + name for name in data["sessions"]})
                and set(data["copy"]) <= COPY | HOMES, "invalid transfer paths")
        if action == "finish":
            require(args.drained and data["phase"] == "sealed", "requires sealed transfer and --drained")
            transfer.finish(data)
        elif action == "rollback":
            require(data["phase"] in ("copying", "moving", "ready"), "rollback unavailable after seal")
            transfer.rollback(data)
        else:
            require(data["phase"] == "ready", "transfer is not ready")
            data["observed"] = transfer.verify(data)
            if action == "seal":
                transfer.save(data, "sealed")
    print(json.dumps(data, sort_keys=True, indent=2))


if __name__ == "__main__":
    try:
        main()
    except (ValueError, OSError, KeyError, TypeError, shutil.Error) as err:
        sys.exit(f"handoff stopped: {err}")

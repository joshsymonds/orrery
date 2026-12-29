"""One-time transfer of v0.107.0 tmux options on a single, explicitly named server."""

import argparse
import os
from pathlib import Path
import subprocess
import sys


PANE = set("id state changed seen question summary conversation_summary label context "
           "claude_session transcript tool cwd turn_start held command".split())
PREFIX = ("@orrery_", "@vada_")


def move(socket, action):
    identity = socket.stat()
    if not socket.is_absolute() or not socket.is_socket() or identity.st_uid != os.getuid():
        raise ValueError("expected an absolute socket owned by the current user")

    def tmux(*args):
        if not os.path.samestat(identity, socket.stat()):
            raise ValueError("tmux server changed")
        result = subprocess.run(["tmux", "-N", "-S", str(socket), *args], capture_output=True)
        if result.returncode:
            raise ValueError(f"tmux {args[0]} failed, keep the fence")
        return result.stdout.removesuffix(b"\n")

    def read():
        before, after = {}, {}
        targets = set()
        for scope, command, field, allowed in (
                ("", "list-sessions", "#{session_id}", {"dir"}),
                ("p", "list-panes", "#{pane_id}", PANE)):
            ids = tmux(command, *(["-a"] if scope else []), "-F", field)
            for target in set(ids.splitlines()):
                targets.add(target)
                args = (["-p"] if scope else []) + ["-t", target]
                for line in tmux("show-options", *args).splitlines():
                    option = os.fsdecode(line.partition(b" ")[0])
                    if not option.startswith(PREFIX):
                        continue
                    namespace, key = option.split("_", 1)
                    if key not in allowed:
                        raise ValueError(f"unexpected option {option} on {os.fsdecode(target)}")
                    dest = before if namespace + "_" == PREFIX[0] else after
                    dest[scope, target, key] = tmux("show-options", "-v", *args, option)
        return targets, before, after

    def write(item, prefix, value=None):
        scope, target, key = item
        args = ["-p"] if scope else []
        if value is None:
            tmux("set-option", "-u", *args, "-t", target, prefix + key)
        else:
            # A terminal semicolon is command syntax even in an argv element.
            literal = value[:-1] + b"\\;" if value.endswith(b";") else value
            tmux("set-option", *args, "-t", target, prefix + key, literal)

    targets, old, new = read()
    if any(old[k] != new[k] for k in old.keys() & new.keys()):
        raise ValueError("conflicting pane or session values")
    if action == "plan":
        if new:
            raise ValueError("destination options already present before staging")
        print(f"{len(targets)} targets, {len(old)} source options")
        return
    # A new-only entry could belong to a live client. Never guess its origin.
    if new.keys() - old.keys() and action != "retire":
        raise ValueError("unexpected destination options")
    if action == "stage":
        for item in old.keys() - new.keys():
            write(item, PREFIX[1], old[item])
        expected = (targets, old, old)
    elif action == "rollback":
        for item in new:
            write(item, PREFIX[1])
        expected = (targets, old, {})
    else:
        if old.keys() - new.keys():
            raise ValueError("stage and verify all options before retiring")
        for item in old:
            write(item, PREFIX[0])
        expected = (targets, {}, new)
    if read() != expected:
        raise ValueError("tmux state changed during transfer, keep the fence")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument("socket", type=Path)
    parser.add_argument("action", choices=("plan", "stage", "rollback", "retire"))
    parser.add_argument("--fenced", action="store_true")
    args = parser.parse_args()
    if args.action != "plan" and not args.fenced:
        parser.error("writes require --fenced")
    try:
        move(args.socket, args.action)
    except (ValueError, OSError, subprocess.CalledProcessError) as exc:
        sys.exit(f"tmux transfer stopped: {exc}")

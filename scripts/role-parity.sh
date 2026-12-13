#!/usr/bin/env bash
# role-parity.sh checks the deployed role registry against the step arguments `orrery roles --file` renders and
# checks every name in flight against the same registry, reading the store read-only.
#
#   scripts/role-parity.sh [--since-release]
#
# It compares harness, model, effort, prompt and tools. Claude needs --effort before --agents when configured and
# StructuredOutput on a schema step's explicit allow list. Codex carries the role as app-server config instead.
# To also compare a previous deployment,
# pass ROLES_TOML pointing at its role-to-agent map and AGENTS_DIR at
# its agent files. The comparison expects those agents' disallowedTools and no allow list.
# It checks the inherited Claude Director defaults or the native Director's exact configuration, and each name in flight with the
# role it resolves to. A name in flight is the judge of a Requirement's evidence item (epic_requirements.item), the judge
# of each primary, additional or versioned task proof, the current or checking writer of an open task, the agent of an
# agent gate or an agent reviewer, when the epic that names it is not released, done or closed, and the agent of each
# live step. A name
# resolves when the role file defines it, or when it is an orrery-reviewer-* name that a steps row's agents defines.
# Any difference or unresolved name is printed and the script exits 1.
#
# --since-release also prints, for the released commit (RELEASED_COMMIT, else HEAD of the checkout): whether the orreryd
# unit runs a build that holds it, each step started since its committer time with its role and end, each failed step
# whose reason names its role, and each role-file error in orreryd's log since then. Any of those problems exits 1.
#
# The registry is $XDG_CONFIG_HOME/orrery/role-definitions.toml, else ~/.config/orrery/role-definitions.toml.
# AGENTS_DIR defaults to ~/.claude/agents. The store is the one orreryd opens:
# $XDG_STATE_HOME/orrery/orrery.db, else ~/.local/state/orrery/orrery.db. It is read with SQLite's mode=ro, through
# python3's sqlite3 module, which the controller has and the dev shell has. The check then compares the store's files
# before and after the read, and fails when the read created or removed one. A running orreryd writes its own store
# files, so that comparison cannot show that the reader itself wrote nothing into a file that already exists.
#
# Every input and command is overridable for tests: ORRERY_BIN (the orrery binary; default is a build of ./cmd/orrery
# from the checkout in a temp dir), ROLES_TOML, ROLE_DEFINITIONS, AGENTS_DIR, ORRERY_STORE, ORRERY_CHECKOUT (default this
# script's checkout), RELEASED_COMMIT, ORRERYD_UNIT (default orreryd.service), ORRERYD_EXE (default: the executable of the
# unit's MainPID), PYTHON, GIT, GO, SYSTEMCTL and JOURNALCTL.
set -euo pipefail

usage() {
    echo "usage: scripts/role-parity.sh [--since-release]" >&2
    exit 2
}

die() {
    echo "role-parity: $*" >&2
    exit 1
}

mode=default
if [ "$#" -gt 1 ]; then
    usage
elif [ "$#" -eq 1 ]; then
    if [ "$1" = --since-release ]; then
        mode=since
    else
        usage
    fi
fi

here=$(cd "$(dirname "$0")" && pwd)
checkout=${ORRERY_CHECKOUT:-$(dirname "$here")}

if [ -n "${XDG_CONFIG_HOME:-}" ]; then
    config_dir=$XDG_CONFIG_HOME
elif [ -n "${HOME:-}" ]; then
    config_dir=$HOME/.config
else
    die "neither XDG_CONFIG_HOME nor HOME is set"
fi
if [ -n "${XDG_STATE_HOME:-}" ]; then
    state_dir=$XDG_STATE_HOME
elif [ -n "${HOME:-}" ]; then
    state_dir=$HOME/.local/state
else
    die "neither XDG_STATE_HOME nor HOME is set"
fi
if [ -n "${ROLES_TOML:-}" ] && [ -z "${AGENTS_DIR:-}" ] && [ -z "${HOME:-}" ]; then
    die "HOME is not set, so the agent folder ~/.claude/agents is unknown"
fi

role_definitions=${ROLE_DEFINITIONS:-$config_dir/orrery/role-definitions.toml}
agents_dir=${AGENTS_DIR:-${HOME:-}/.claude/agents}
store=${ORRERY_STORE:-$state_dir/orrery/orrery.db}
python=${PYTHON:-python3}
git_cmd=${GIT:-git}
go_cmd=${GO:-go}
systemctl_cmd=${SYSTEMCTL:-systemctl}
journalctl_cmd=${JOURNALCTL:-journalctl}

command -v "$python" >/dev/null 2>&1 || die "$python is not on PATH"

if [ -n "${ORRERY_BIN:-}" ]; then
    bin=$ORRERY_BIN
else
    build_dir=$(mktemp -d)
    trap 'rm -rf "$build_dir"' EXIT
    (cd "$checkout" && "$go_cmd" build -o "$build_dir/orrery" ./cmd/orrery) || die "build ./cmd/orrery in $checkout"
    bin=$build_dir/orrery
fi

roles_out=$("$bin" roles --file "$role_definitions") || die "orrery roles --file $role_definitions failed"

# The program reads the output of orrery roles on stdin and the mode as its argument. It prints one line per fact and
# exits 1 when any line is a difference, an unresolved name or a failure.
read -r -d '' program <<'PY' || true
import datetime
import json
import os
import re
import sqlite3
import subprocess
import sys
import tomllib
import urllib.parse

FAILED_ENDS = ("failed", "checks_failed", "gate_failed")
INLINE_PREFIX = "orrery-reviewer-"
STEP_FLAGS = re.compile(r"^  step: (?:--effort (\S+) )?--agents ")
CODEX_CONFIG = "  step: codex app-server config: "
CODEX_DIRECTOR = "  director: codex app-server config: "
COMMIT = re.compile(r"^([0-9a-f]{40}|[0-9a-f]{64})$")
OPEN_PHASE = "e.phase NOT IN ('released', 'done') AND e.phase NOT LIKE 'closed%'"

env = os.environ
mode = sys.argv[1]
problems = 0


def say(line):
    print(line)


def flag(line):
    global problems
    problems += 1
    print(line)


def fail_setup(message):
    print(f"role-parity: {message}", file=sys.stderr)
    sys.exit(1)


def run(argv):
    try:
        return subprocess.run(argv, capture_output=True, text=True, check=False)
    except OSError as err:
        fail_setup(f"run {argv[0]}: {err}")


def git(*args):
    result = run([env["GIT"], "-C", env["CHECKOUT"], *args])
    if result.returncode != 0:
        fail_setup(f"git {' '.join(args)}: {result.stderr.strip()}")
    return result.stdout.strip()


def read_roles_toml(path):
    try:
        with open(path, "rb") as handle:
            return tomllib.load(handle)
    except FileNotFoundError:
        fail_setup(f"no deployed roles file {path}")
    except (OSError, tomllib.TOMLDecodeError) as err:
        fail_setup(f"read deployed roles file {path}: {err}")


def parse_roles(text):
    decoder = json.JSONDecoder()
    roles = {}
    directors = {}
    name = None
    for line in text.split("\n"):
        if line.startswith("role "):
            name = line[len("role "):].strip()
        elif name is not None and line.startswith((CODEX_CONFIG, CODEX_DIRECTOR)):
            director = line.startswith(CODEX_DIRECTOR)
            try:
                config = json.loads(line.removeprefix(CODEX_DIRECTOR if director else CODEX_CONFIG))
            except ValueError as err:
                fail_setup(f"the Codex config of role {name} is not JSON: {err}")
            if not isinstance(config, dict) or config.get("harness") != "codex":
                fail_setup(f"{name}: expected a Codex role config")
            if director:
                directors[name] = config
                name = None
            else:
                roles[name] = config
        elif name is not None and line.startswith("  step: "):
            flags = STEP_FLAGS.match(line)
            if not flags:
                fail_setup(f"{name}: expected [--effort LEVEL] --agents on the step line")
            try:
                agents, end = decoder.raw_decode(line, flags.end())
            except ValueError as err:
                fail_setup(f"the step line of role {name} is not JSON: {err}")
            if not isinstance(agents, dict) or not isinstance(agents.get(name), dict):
                fail_setup(f"the step line of role {name} does not define it")
            if line[end:] != f" --agent {name} --strict-mcp-config":
                flag(f"{name}: unexpected arguments after --agents: {line[end:]}")
            effort = flags.group(1) or ""
            agent_effort = agents[name].get("effort", "")
            if effort != agent_effort:
                flag(f"{name} --effort differs: step {json.dumps(effort)}, agent {json.dumps(agent_effort)}")
            roles[name] = {**agents[name], "harness": "claude"}
            name = None
    for name, role in roles.items():
        if role["harness"] == "codex" and directors.get(name) != role:
            flag(f"{name}: Codex Director config differs from the step config or is missing")
    return roles


def role_view(definition):
    return {
        "model": definition.get("model", ""),
        "effort": definition.get("effort", ""),
        "prompt": definition.get("prompt", ""),
        "allow": definition.get("tools"),
        "deny": list(definition.get("disallowedTools", [])),
    }


def trim_blank(lines):
    start, end = 0, len(lines)
    while start < end and lines[start].strip() == "":
        start += 1
    while end > start and lines[end - 1].strip() == "":
        end -= 1
    return lines[start:end]


def unquote(value):
    if len(value) >= 2 and value[0] == value[-1] and value[0] in "\"'":
        return value[1:-1]
    return value


def read_agent(path):
    with open(path, encoding="utf-8") as handle:
        lines = handle.read().split("\n")
    front = {}
    body = lines
    if lines and lines[0].strip() == "---":
        for index in range(1, len(lines)):
            if lines[index].strip() == "---":
                break
        else:
            raise ValueError("its frontmatter has no closing ---")
        for line in lines[1:index]:
            key, colon, value = line.partition(":")
            if colon:
                front[key.strip()] = unquote(value.strip())
        body = lines[index + 1:]
    deny = [item.strip() for item in front.get("disallowedTools", "").split(",") if item.strip()]
    return {
        "model": front.get("model", ""),
        "effort": front.get("effort", ""),
        "deny": deny,
        "prompt": "\n".join(trim_blank(body)),
    }


def check_key(label, definition, source, expected):
    got = role_view(definition)
    for field in ("model", "effort", "prompt", "tools"):
        if field == "tools":
            have = {key: got[key] for key in ("allow", "deny")}
            want = {"allow": expected.get("allow"), "deny": expected["deny"]}
        else:
            have, want = got[field], expected.get(field, "")
        if have == want:
            say(f"{label} {field} same")
        else:
            flag(f"{label} {field} differs: role {json.dumps(have, ensure_ascii=False)}, "
                 f"{source} {json.dumps(want, ensure_ascii=False)}")


def check_registry(registry, roles):
    for name in sorted(roles.keys() - registry.keys()):
        flag(f"{name}: step arguments for a role missing from the registry")
    for name, role in sorted(registry.items()):
        if name not in roles:
            flag(f"{name}: no step arguments for this registry role")
            continue
        harness = roles[name]["harness"]
        if harness != role.get("harness"):
            flag(f"{name} harness differs: role {json.dumps(harness)}, registry {json.dumps(role.get('harness'))}")
        tools = role.get("tools", {})
        allow = tools.get("allow")
        if role.get("harness") == "claude" and allow is not None and "StructuredOutput" not in allow:
            allow = [*allow, "StructuredOutput"]
        check_key(name, roles[name], "registry", {**role, "allow": allow, "deny": tools.get("deny", [])})


def check_keys(config, roles):
    for key in sorted(config):
        value = config[key]
        if not isinstance(value, str) or not value.strip():
            flag(f"{key}: the deployed roles file must name an agent for it, as a string")
            continue
        agent_name = value.strip()
        path = os.path.join(env["AGENTS_DIR"], agent_name + ".md")
        if key not in roles:
            flag(f"{key} {path}: role {key} is not defined in the role file")
            continue
        try:
            agent = read_agent(path)
        except FileNotFoundError:
            flag(f"{key} {path}: agent file is missing")
            continue
        except (OSError, ValueError) as err:
            flag(f"{key} {path}: cannot read agent file: {err}")
            continue
        check_key(f"{key} {path}", roles[key], "agent file", agent)


def check_director(roles):
    if "director" not in roles:
        flag("director is not defined in the role file")
        return
    if roles["director"]["harness"] == "codex":
        say("director defined with native Codex configuration")
        return
    view = role_view(roles["director"])
    if view["model"] or view["effort"] or view["prompt"] or view["allow"] is not None or view["deny"]:
        flag(f"director is defined with something set: model {json.dumps(view['model'])}, "
             f"effort {json.dumps(view['effort'])}, prompt {json.dumps(view['prompt'], ensure_ascii=False)}, "
             f"deny {json.dumps(view['deny'])}, allow list {json.dumps(view['allow'])}")
    else:
        say("director defined with nothing set")


def store_files(path):
    folder, base = os.path.split(os.path.abspath(path))
    files = {}
    for name in os.listdir(folder):
        if name == base or name.startswith(base + "-"):
            try:
                files[name] = os.stat(os.path.join(folder, name)).st_ino
            except FileNotFoundError:
                continue
    return files


def open_store(path):
    uri = "file:" + urllib.parse.quote(os.path.abspath(path)) + "?mode=ro"
    try:
        conn = sqlite3.connect(uri, uri=True, timeout=5)
        conn.execute("PRAGMA query_only = ON")
        conn.execute("BEGIN")
    except sqlite3.Error as err:
        fail_setup(f"open store {path} read-only: {err}")
    return conn


def judge_of(item_json, label):
    if not item_json:
        return ""
    try:
        item = json.loads(item_json)
    except ValueError as err:
        flag(f"evidence item of {label} is not JSON: {err}")
        return ""
    if not isinstance(item, dict):
        return ""
    judge = item.get("judge", "")
    if not isinstance(judge, str):
        flag(f"judge of {label} is not a string")
        return ""
    return judge


def in_flight_owners(conn):
    owners = []
    for epic, rid, item in conn.execute(
        "SELECT r.epic, r.id, r.item FROM epic_requirements r JOIN epics e ON e.id = r.epic "
        f"WHERE {OPEN_PHASE} ORDER BY r.epic, r.position"
    ):
        judge = judge_of(item, f"requirement {rid} of epic {epic}")
        if judge:
            owners.append((f"judge of requirement {rid} of epic {epic}", judge))
    for epic, seq, evidence in conn.execute(
        "SELECT t.epic, t.seq, t.evidence FROM epic_tasks t JOIN epics e ON e.id = t.epic "
        f"WHERE {OPEN_PHASE} ORDER BY t.epic, t.seq"
    ):
        judge = judge_of(evidence, f"task {seq} of epic {epic}")
        if judge:
            owners.append((f"judge of task {seq} of epic {epic}", judge))
    for epic, seq, pos, proof in conn.execute(
        "SELECT t.epic, t.seq, p.key, p.value FROM epic_tasks t JOIN epics e ON e.id = t.epic "
        f"JOIN json_each(t.additional_evidence) p WHERE {OPEN_PHASE} ORDER BY t.epic, t.seq, p.key"
    ):
        label = f"task {seq} proof {pos + 2} of epic {epic}"
        judge = judge_of(proof, label)
        if judge:
            owners.append((f"judge of {label}", judge))
    for epic, seq, version, evidence in conn.execute(
        "SELECT v.epic, v.task, v.version, v.evidence FROM epic_task_versions v JOIN epics e ON e.id = v.epic "
        f"WHERE {OPEN_PHASE} AND v.evidence IS NOT NULL ORDER BY v.epic, v.task, v.version"
    ):
        judge = judge_of(evidence, f"task {seq} version {version} of epic {epic}")
        if judge:
            owners.append((f"judge of task {seq} version {version} of epic {epic}", judge))
    for epic, name, agent in conn.execute(
        "SELECT g.epic, g.name, g.agent FROM epic_gates g JOIN epics e ON e.id = g.epic "
        f"WHERE {OPEN_PHASE} AND g.agent <> '' ORDER BY g.epic, g.position"
    ):
        owners.append((f"agent gate {name} of epic {epic}", agent))
    for epic, name, agent in conn.execute(
        "SELECT v.epic, v.name, v.agent FROM epic_reviewers v JOIN epics e ON e.id = v.epic "
        f"WHERE {OPEN_PHASE} AND v.agent <> '' ORDER BY v.epic, v.position"
    ):
        owners.append((f"agent reviewer {name} of epic {epic}", agent))
    for sid, agent in conn.execute("SELECT id, agent FROM steps WHERE end_value = '' ORDER BY started, id"):
        owners.append((f"live step {sid}", agent))
    return owners


def inline_defined(conn, name, cache):
    if name not in cache:
        found = False
        for (agents,) in conn.execute("SELECT agents FROM steps WHERE agents LIKE ?", (f'%"{name}"%',)):
            try:
                defined = json.loads(agents)
            except ValueError:
                continue
            if isinstance(defined, dict) and name in defined:
                found = True
                break
        cache[name] = found
    return cache[name]


def check_writers(conn, registry):
    # A checking version can still be refused, so both its choice and the current choice must resolve.
    for epic, seq, current, pending in conn.execute(f"""
        SELECT t.epic, t.seq,
            COALESCE((SELECT v.writer FROM epic_task_versions v WHERE v.epic=t.epic AND v.task=t.seq
                      AND v.state='applied' AND v.writer <> '' ORDER BY v.version DESC LIMIT 1), t.writer),
            (SELECT v.writer FROM epic_task_versions v WHERE v.epic=t.epic AND v.task=t.seq
             AND v.state='checking' ORDER BY v.version DESC LIMIT 1)
        FROM epic_tasks t JOIN epics e ON e.id=t.epic WHERE {OPEN_PHASE} AND t.status='open'
        ORDER BY t.epic, t.seq
    """):
        for label, name in (("writer", current), ("checking writer", pending)):
            if not name:
                continue
            text = f"in flight: {label} of task {seq} of epic {epic} names {name}"
            if registry.get(name, {}).get("writer_guide", "").strip():
                say(f"{text}; eligible")
            else:
                flag(f"{text}; not an eligible writer")


def check_in_flight(conn, roles):
    cache = {}
    for text, name in in_flight_owners(conn):
        if not name:
            flag(f"in flight: {text} names no agent; unresolved")
        elif name in roles:
            say(f"in flight: {text} names {name}; resolves to role {name}")
        elif name.startswith(INLINE_PREFIX) and inline_defined(conn, name, cache):
            say(f"in flight: {text} names {name}; resolves to role {name} (inline reviewer)")
        else:
            flag(f"in flight: {text} names {name}; unresolved")


def release_facts():
    released = env["RELEASED_COMMIT"] or git("rev-parse", "--verify", "HEAD^{commit}")
    stamp = int(git("show", "-s", "--format=%ct", released))
    when = datetime.datetime.fromtimestamp(stamp, datetime.timezone.utc).isoformat()
    say(f"release commit {released} at {when}")
    build = orreryd_build()
    if build is not None:
        result = run([env["GIT"], "-C", env["CHECKOUT"], "merge-base", "--is-ancestor", released, build])
        if result.returncode == 0:
            say(f"orreryd build {build} holds released commit {released}")
        elif result.returncode == 1:
            flag(f"orreryd build {build} does not hold released commit {released}")
        else:
            flag(f"orreryd build {build} cannot be compared with released commit {released}: "
                 f"{result.stderr.strip()}")
    return released, stamp


def orreryd_build():
    exe = env["ORRERYD_EXE"]
    unit = env["ORRERYD_UNIT"]
    if not exe:
        result = run([env["SYSTEMCTL"], "--user", "show", "-p", "MainPID", "--value", unit])
        pid = result.stdout.strip()
        if result.returncode != 0 or not pid.isdigit() or pid == "0":
            flag(f"orreryd unit {unit} has no running process: {result.stderr.strip() or pid!r}")
            return None
        try:
            exe = os.readlink(f"/proc/{pid}/exe")
        except OSError as err:
            flag(f"read the executable of orreryd process {pid}: {err}")
            return None
    commit_file = os.path.join(os.path.dirname(os.path.dirname(exe)), "share", "orrery", "commit")
    try:
        with open(commit_file, encoding="utf-8") as handle:
            commit = handle.read().strip()
    except OSError as err:
        flag(f"orreryd build {exe} records no commit: {err}")
        return None
    if not COMMIT.match(commit):
        flag(f"{commit_file} holds {commit!r}, not a full commit id")
        return None
    return commit


def steps_since(conn, stamp, roles_of):
    rows = conn.execute(
        "SELECT id, agent, end_value, reason, started FROM steps WHERE started >= ? ORDER BY started, id", (stamp,)
    ).fetchall()
    for sid, agent, end, reason, started in rows:
        say(f"step {sid} role {agent} started {started} end {end or 'running'}")
        if end not in FAILED_ENDS:
            continue
        names = sorted({agent, *roles_of.get(agent, [])})
        named = [name for name in names if name and name in reason]
        if named:
            flag(f"failed step {sid} role {agent} ended {end}, reason names {', '.join(named)}: {reason}")


def role_file_errors(stamp):
    unit = env["ORRERYD_UNIT"]
    result = run([env["JOURNALCTL"], "--user", "-u", unit, "--since", f"@{stamp}", "--no-pager", "-o", "cat"])
    if result.returncode != 0:
        flag(f"read the log of {unit}: {result.stderr.strip()}")
        return
    for line in result.stdout.splitlines():
        if "role file" in line:
            flag(f"role file error in the log of {unit} since the release: {line}")


def check_all():
    registry = read_roles_toml(env["ROLE_DEFINITIONS"])
    roles = parse_roles(sys.stdin.read())
    check_registry(registry, roles)
    config = read_roles_toml(env["ROLES_TOML"]) if env.get("ROLES_TOML") else {}
    roles_of = {}
    for key, value in config.items():
        if isinstance(value, str):
            roles_of.setdefault(value.strip(), []).append(key)
    check_keys(config, roles)
    check_director(roles)
    released = None
    if mode == "since":
        released = release_facts()
    store = env["ORRERY_STORE"]
    if not os.path.isfile(store):
        fail_setup(f"no store at {store}")
    before = store_files(store)
    conn = open_store(store)
    try:
        check_in_flight(conn, roles)
        check_writers(conn, registry)
        if released is not None:
            steps_since(conn, released[1], roles_of)
    finally:
        conn.close()
    after = store_files(store)
    if after != before:
        flag(f"the store read created or removed a store file: before {before}, after {after}")
    if released is not None:
        role_file_errors(released[1])


def main():
    try:
        check_all()
    except (OSError, sqlite3.Error) as err:
        fail_setup(f"read store: {err}")
    sys.exit(1 if problems else 0)


main()
PY

export ROLE_DEFINITIONS=$role_definitions
export AGENTS_DIR=$agents_dir
export ORRERY_STORE=$store
export CHECKOUT=$checkout
export RELEASED_COMMIT=${RELEASED_COMMIT:-}
export ORRERYD_UNIT=${ORRERYD_UNIT:-orreryd.service}
export ORRERYD_EXE=${ORRERYD_EXE:-}
export GIT=$git_cmd
export SYSTEMCTL=$systemctl_cmd
export JOURNALCTL=$journalctl_cmd

status=0
printf '%s\n' "$roles_out" | "$python" -I -c "$program" "$mode" || status=$?
exit "$status"

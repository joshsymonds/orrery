#!/usr/bin/env bash
# role-parity-test.sh runs scripts/role-parity.sh against fixtures built in a temp dir: a deployed roles.toml, agent files,
# a role-definitions.toml, a store read through SQLite, a git checkout whose HEAD is the released commit, and stub
# commands for `orrery roles` and journalctl. It prints PASS or FAIL for each case and exits 1 when any case fails.
set -uo pipefail

here=$(cd "$(dirname "$0")" && pwd)
script=$here/role-parity.sh
python=${PYTHON:-python3}

fix=$(mktemp -d)
trap 'rm -rf "$fix"' EXIT
failures=0

# expect NAME DETAIL COMMAND... runs COMMAND, prints PASS NAME when it succeeds and FAIL NAME with DETAIL when it does not.
expect() {
    local name=$1 detail=$2
    shift 2
    if "$@"; then
        echo "PASS $name"
    else
        echo "FAIL $name"
        printf '%s\n' "$detail" | sed 's/^/    /'
        failures=$((failures + 1))
    fi
}

# has_line TEXT LINE succeeds when TEXT holds LINE as a whole line.
has_line() {
    printf '%s\n' "$1" | grep -Fxq -- "$2"
}

# has_text TEXT FRAGMENT succeeds when TEXT holds FRAGMENT.
has_text() {
    printf '%s\n' "$1" | grep -Fq -- "$2"
}

# all_lines TEXT LINE... succeeds when TEXT holds every LINE as a whole line.
all_lines() {
    local text=$1 line
    shift
    for line in "$@"; do
        has_line "$text" "$line" || return 1
    done
}

# none_have TEXT FRAGMENT succeeds when TEXT holds no line with FRAGMENT.
none_have() {
    ! has_text "$1" "$2"
}

# The deployed inputs: roles.toml maps each role to an agent file, and the agent files hold the model, effort, tools and
# prompt the role must give.
home=$fix/home
agents=$home/.claude/agents
config=$fix/config/orrery
mkdir -p "$agents" "$config"

cat > "$config/roles.toml" <<'EOF'
planner = "planner"
judge = "judge"
reviewer = "review-agent"
EOF

cat > "$config/role-definitions.toml" <<'EOF'
[director]
harness = "claude"

[judge]
harness = "claude"
prompt = "Judge the evidence."

[planner]
harness = "claude"
model = "opus"
effort = "high"
prompt = """Plan the change.
Keep it small."""

[planner.tools]
deny = ["Bash", "Edit"]

[reviewer]
harness = "claude"
model = "sonnet"
prompt = "Review the change."

[reviewer.tools]
deny = ["Bash"]
EOF

cat > "$agents/planner.md" <<'EOF'
---
name: planner
description: Plans a change.
model: opus
effort: high
disallowedTools: Bash, Edit
---

Plan the change.
Keep it small.

EOF

cat > "$agents/judge.md" <<'EOF'
---
name: judge
description: Judges evidence.
---
Judge the evidence.
EOF

cat > "$agents/review-agent.md" <<'EOF'
---
name: review-agent
description: Reviews a change.
model: sonnet
disallowedTools: Bash
---
Review the change.
EOF

# The output of `orrery roles --file`, as the candidate prints it. Each role's step line carries its --agents JSON.
cat > "$fix/roles-match.txt" <<'EOF'
role director
  harness: claude
  model: (default)
  effort: (default)
  prompt: (default)
  tools.allow: every tool
  tools.deny: none
  step: --agents {"director":{"description":"orrery role director","prompt":""}} --agent director --strict-mcp-config
  director: (none)
role judge
  harness: claude
  model: (default)
  effort: (default)
  prompt:
    Judge the evidence.
  tools.allow: every tool
  tools.deny: none
  step: --agents {"judge":{"description":"orrery role judge","prompt":"Judge the evidence."}} --agent judge --strict-mcp-config
  director: --append-system-prompt Judge the evidence.
role planner
  harness: claude
  model: opus
  effort: high
  prompt:
    Plan the change.
    Keep it small.
  tools.allow: every tool
  tools.deny: Bash,Edit
  step: --agents {"planner":{"description":"orrery role planner","disallowedTools":["Bash","Edit"],"effort":"high","model":"opus","prompt":"Plan the change.\nKeep it small."}} --agent planner --strict-mcp-config
  director: --model opus --effort high
role reviewer
  harness: claude
  model: sonnet
  effort: (default)
  prompt:
    Review the change.
  tools.allow: every tool
  tools.deny: Bash
  step: --agents {"reviewer":{"description":"orrery role reviewer","disallowedTools":["Bash"],"model":"sonnet","prompt":"Review the change."}} --agent reviewer --strict-mcp-config
  director: --model sonnet
EOF

# The same output with the planner's model changed, so the role no longer matches its agent file.
sed 's/"model":"opus"/"model":"sonnet"/; s/^  model: opus$/  model: sonnet/' "$fix/roles-match.txt" > "$fix/roles-model.txt"

# The store, read as orreryd's store is, with the tables the script reads. Epic e2 is released and e3 is closed, so their
# judges are not in flight. Step s2 is a live inline reviewer defined by its own agents JSON. Step s5 failed with a reason
# that names its role, and s6 failed with one that does not.
cat > "$fix/store.sql" <<'EOF'
CREATE TABLE epics (id TEXT PRIMARY KEY, phase TEXT NOT NULL);
CREATE TABLE epic_requirements (epic TEXT NOT NULL, position INTEGER NOT NULL, id TEXT NOT NULL,
    evidence TEXT NOT NULL, PRIMARY KEY (epic, position));
CREATE TABLE epic_tasks (epic TEXT NOT NULL, seq INTEGER NOT NULL, evidence TEXT NOT NULL,
    PRIMARY KEY (epic, seq));
CREATE TABLE epic_gates (epic TEXT NOT NULL, position INTEGER NOT NULL, name TEXT NOT NULL, agent TEXT NOT NULL,
    PRIMARY KEY (epic, position));
CREATE TABLE epic_reviewers (epic TEXT NOT NULL, position INTEGER NOT NULL, name TEXT NOT NULL, agent TEXT NOT NULL,
    PRIMARY KEY (epic, position));
CREATE TABLE steps (id TEXT PRIMARY KEY, agent TEXT NOT NULL, agents TEXT NOT NULL, started INTEGER NOT NULL,
    end_value TEXT NOT NULL, reason TEXT NOT NULL);
INSERT INTO epics VALUES ('e1', 'building'), ('e2', 'released'), ('e3', 'closed_shipped');
INSERT INTO epic_requirements VALUES ('e1', 0, 'R1', '{"capture":[],"judge":"judge","conclusion":"it works"}');
INSERT INTO epic_requirements VALUES ('e2', 0, 'R9', '{"judge":"ghost-released"}');
INSERT INTO epic_requirements VALUES ('e3', 0, 'R8', '{"judge":"ghost-closed"}');
INSERT INTO epic_tasks VALUES ('e1', 1, '{"judge":"reviewer","conclusion":"done"}');
INSERT INTO epic_tasks VALUES ('e1', 2, '');
INSERT INTO epic_gates VALUES ('e1', 0, 'judge-gate', 'judge');
INSERT INTO epic_reviewers VALUES ('e1', 0, 'review', 'orrery-reviewer-review');
INSERT INTO steps VALUES
    ('s1', 'planner', '', 1699999000, 'done', ''),
    ('s2', 'orrery-reviewer-review', '{"orrery-reviewer-review":{"description":"orrery reviewer review","prompt":"Review."}}', 1700001000, '', ''),
    ('s3', 'planner', '', 1700001500, 'done', ''),
    ('s4', 'planner', '', 1700001600, '', ''),
    ('s5', 'judge', '', 1700001700, 'failed', 'judge: the return did not match its schema'),
    ('s6', 'judge', '', 1700001800, 'gate_failed', 'the gate ran past its limit');
EOF
printf '%s\n' "INSERT INTO epic_gates VALUES ('e1', 1, 'ghost-gate', 'ghost');" > "$fix/ghost.sql"

make_store() {
    "$python" -c 'import sqlite3, sys
db = sqlite3.connect(sys.argv[1])
db.executescript(open(sys.argv[2]).read())
db.commit()
db.close()' "$1" "$2"
}
make_store "$fix/store.db" "$fix/store.sql"
cat "$fix/store.sql" "$fix/ghost.sql" > "$fix/store-ghost.sql"
make_store "$fix/store-ghost.db" "$fix/store-ghost.sql"

# The stub orrery prints the role-file output named by ROLE_OUT, after checking the arguments the script gives it.
mkdir -p "$fix/bin"
cat > "$fix/bin/orrery" <<'EOF'
#!/usr/bin/env bash
if [ "$1" != roles ] || [ "$2" != --file ] || [ ! -f "$3" ]; then
    echo "stub orrery: unexpected arguments: $*" >&2
    exit 2
fi
cat "$ROLE_OUT"
EOF
chmod +x "$fix/bin/orrery"

# The stub journalctl records its arguments beside the journal it prints.
cat > "$fix/bin/journalctl" <<'EOF'
#!/usr/bin/env bash
printf '%s ' "$@" > "$JOURNAL_FILE.args"
cat "$JOURNAL_FILE"
EOF
chmod +x "$fix/bin/journalctl"

# The released checkout: a base commit, then the released commit at 1700000500. Its build file names it.
repo=$fix/repo
git init -q "$repo"
git_commit() {
    GIT_AUTHOR_DATE="@$1 +0000" GIT_COMMITTER_DATE="@$1 +0000" \
        git -C "$repo" -c user.name=role-parity -c user.email=role-parity@example.invalid \
        -c commit.gpgsign=false commit -q --allow-empty -m "$2"
}
git_commit 1699990000 base
git_commit 1700000500 released
released=$(git -C "$repo" rev-parse HEAD)
mkdir -p "$fix/root/bin" "$fix/root/share/orrery"
: > "$fix/root/bin/orreryd"
printf '%s\n' "$released" > "$fix/root/share/orrery/commit"

cat > "$fix/journal.txt" <<'EOF'
Dec 09 09:00:00 ultraviolet orreryd-start[1]: level=INFO msg="step judge verdict" step=s5
Dec 09 09:30:00 ultraviolet orreryd-start[1]: level=ERROR msg="start epic: role file /home/u/.config/orrery/roles.toml names no judge agent"
EOF

# run_parity ROLE_OUT STORE [MODE] runs role-parity.sh with the fixtures' inputs, plus the variables in the extra array, and
# sets out to its output and status to its exit status.
extra=()
run_parity() {
    local role_out=$1 store=$2
    shift 2
    out=$(env -i PATH="$PATH" HOME="$home" ORRERY_BIN="$fix/bin/orrery" ROLE_OUT="$role_out" \
        ROLES_TOML="$config/roles.toml" ROLE_DEFINITIONS="$config/role-definitions.toml" \
        AGENTS_DIR="$agents" ORRERY_STORE="$store" \
        ${extra[@]+"${extra[@]}"} "$script" "$@" 2>&1)
    status=$?
}

# store_state prints the store directory's files with their inodes, sizes and mtimes, for the read-only case.
store_state() {
    find "$fix" -maxdepth 1 -name 'store*.db*' -printf '%f %i %s %T@\n' | sort
}

planner_lines=(
    "planner $agents/planner.md model same"
    "planner $agents/planner.md effort same"
    "planner $agents/planner.md prompt same"
    "planner $agents/planner.md tools same"
)
judge_lines=(
    "judge $agents/judge.md model same"
    "judge $agents/judge.md effort same"
    "judge $agents/judge.md prompt same"
    "judge $agents/judge.md tools same"
)
reviewer_lines=(
    "reviewer $agents/review-agent.md model same"
    "reviewer $agents/review-agent.md effort same"
    "reviewer $agents/review-agent.md prompt same"
    "reviewer $agents/review-agent.md tools same"
)

# Case 1: the roles match their agent files.
state_before=$(store_state)
run_parity "$fix/roles-match.txt" "$fix/store.db"
match_out=$out
match_status=$status
state_after=$(store_state)
echo "role-parity output for the matching fixture (exit $match_status):"
printf '%s\n' "$match_out" | sed 's/^/    /'
expect "match: model, effort, prompt and tools each say same for every roles.toml key" "$match_out" \
    all_lines "$match_out" "${planner_lines[@]}" "${judge_lines[@]}" "${reviewer_lines[@]}"
expect "match: director is defined with nothing set" "$match_out" \
    has_line "$match_out" "director defined with nothing set"
expect "match: each name in flight resolves to its role" "$match_out" \
    all_lines "$match_out" \
    "in flight: judge of requirement R1 of epic e1 names judge; resolves to role judge" \
    "in flight: judge of task 1 of epic e1 names reviewer; resolves to role reviewer" \
    "in flight: agent gate judge-gate of epic e1 names judge; resolves to role judge" \
    "in flight: agent reviewer review of epic e1 names orrery-reviewer-review; resolves to role orrery-reviewer-review (inline reviewer)" \
    "in flight: live step s2 names orrery-reviewer-review; resolves to role orrery-reviewer-review (inline reviewer)" \
    "in flight: live step s4 names planner; resolves to role planner"
expect "match: names of released and closed epics are not in flight" "$match_out" \
    none_have "$match_out" "ghost-"
expect "match: exits 0" "$match_out (exit $match_status)" test "$match_status" -eq 0
expect "match: the read leaves the store files unchanged" "$state_before" \
    test "$state_before" = "$state_after"

# Case 2: the planner's model differs from its agent file.
run_parity "$fix/roles-model.txt" "$fix/store.db"
expect "model differs: prints both values" "$out" \
    has_line "$out" "planner $agents/planner.md model differs: role \"sonnet\", agent file \"opus\""
expect "model differs: exits non-zero" "$out (exit $status)" test "$status" -ne 0

# Case 3: a name in flight that no role defines.
run_parity "$fix/roles-match.txt" "$fix/store-ghost.db"
expect "unresolved: a name in flight no role defines is printed as unresolved" "$out" \
    has_line "$out" "in flight: agent gate ghost-gate of epic e1 names ghost; unresolved"
expect "unresolved: exits non-zero" "$out (exit $status)" test "$status" -ne 0

# Case 4: --since-release lists the steps started since the release.
extra=(ORRERY_CHECKOUT="$repo" ORRERYD_EXE="$fix/root/bin/orreryd" JOURNALCTL="$fix/bin/journalctl"
    JOURNAL_FILE="$fix/journal.txt")
run_parity "$fix/roles-match.txt" "$fix/store.db" --since-release
since_out=$out
since_status=$status
extra=()
echo "role-parity --since-release output for the fixture (exit $since_status):"
printf '%s\n' "$since_out" | sed 's/^/    /'
expect "since-release: lists the steps started since the release with their role and end" "$since_out" \
    all_lines "$since_out" \
    "step s2 role orrery-reviewer-review started 1700001000 end running" \
    "step s3 role planner started 1700001500 end done" \
    "step s4 role planner started 1700001600 end running" \
    "step s5 role judge started 1700001700 end failed" \
    "step s6 role judge started 1700001800 end gate_failed"
expect "since-release: a step started before the release is not listed" "$since_out" \
    none_have "$since_out" "step s1 "
expect "since-release: orreryd's build holds the released commit" "$since_out" \
    has_line "$since_out" "orreryd build $released holds released commit $released"
expect "since-release: a failed step whose reason names its role is printed" "$since_out" \
    has_line "$since_out" "failed step s5 role judge ended failed, reason names judge: judge: the return did not match its schema"
expect "since-release: a failed step whose reason names no role is not printed as a failure" "$since_out" \
    none_have "$since_out" "failed step s6"
expect "since-release: a role-file error in orreryd's log since the release is printed" "$since_out" \
    has_line "$since_out" "role file error in the log of orreryd.service since the release: Dec 09 09:30:00 ultraviolet orreryd-start[1]: level=ERROR msg=\"start epic: role file /home/u/.config/orrery/roles.toml names no judge agent\""
expect "since-release: the journal is read from the release time" "$(cat "$fix/journal.txt.args")" \
    has_text "$(cat "$fix/journal.txt.args")" "--since @1700000500"
expect "since-release: exits non-zero when a failure is printed" "$since_out (exit $since_status)" \
    test "$since_status" -ne 0

if [ "$failures" -ne 0 ]; then
    echo "role-parity-test: $failures case(s) failed" >&2
    exit 1
fi
echo "role-parity-test: all cases passed"

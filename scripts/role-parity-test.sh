#!/usr/bin/env bash
# role-parity-test.sh runs scripts/role-parity.sh against fixtures built in a temp dir: a deployed roles.toml, agent files,
# a role-definitions.toml, a store built from internal/store/postgres/baseline.sql and read through PostgreSQL, a git checkout whose HEAD
# is the released commit, and stub commands for `orrery roles` and journalctl. It prints PASS or FAIL for each case and
# exits 1 when any case fails.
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

[astra-medium]
harness = "claude"
model = "chatgpt/astra"
effort = "medium"
writer_guide = "Prefer for substantial changes."

[astra-medium.tools]
allow = []

[native]
harness = "codex"
model = "gpt-5"
effort = "medium"
prompt = "Check the change."

[native.tools]
allow = []
deny = ["Agent"]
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

# The output of `orrery roles --file`, including the native Codex config and Claude's --agents JSON.
cat > "$fix/roles-match.txt" <<'EOF'
role astra-medium
  harness: claude
  model: chatgpt/astra
  effort: medium
  prompt: (default)
  writer_guide:
    Prefer for substantial changes.
  tools.allow: none
  tools.deny: none
  step: --effort medium --agents {"astra-medium":{"description":"orrery role astra-medium","effort":"medium","model":"chatgpt/astra","prompt":"","tools":["StructuredOutput"]}} --agent astra-medium --strict-mcp-config
  director: --model chatgpt/astra --effort medium --tools ""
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
role native
  harness: codex
  model: gpt-5
  effort: medium
  prompt:
    Check the change.
  tools.allow: none
  tools.deny: Agent
  step: codex app-server config: {"harness":"codex","model":"gpt-5","effort":"medium","prompt":"Check the change.","tools":[],"disallowedTools":["Agent"]}
  director: codex app-server config: {"harness":"codex","model":"gpt-5","effort":"medium","prompt":"Check the change.","tools":[],"disallowedTools":["Agent"]}
role planner
  harness: claude
  model: opus
  effort: high
  prompt:
    Plan the change.
    Keep it small.
  tools.allow: every tool
  tools.deny: Bash,Edit
  step: --effort high --agents {"planner":{"description":"orrery role planner","disallowedTools":["Bash","Edit"],"effort":"high","model":"opus","prompt":"Plan the change.\nKeep it small."}} --agent planner --strict-mcp-config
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

# The store is built from the repository's own schema, internal/store/postgres/baseline.sql, so the script's queries run against the
# real tables. The rows below fill every NOT NULL column that has no default; a column left out makes the load fail.
#   Epic e1 is building. Its Requirement R1 has prose evidence and the judge in its item; its task 1 has the judge in its
#   evidence item; its task 2 has a version with a NULL evidence and then one whose evidence item names the judge.
#   Epic e2 is released and e3 is closed, so their judges are not in flight.
#   Step s2 is a live inline reviewer defined by its own agents JSON. Step s5 failed with a reason that names its role,
#   and s6 failed with one that does not.
schema=$here/../internal/store/postgres/baseline.sql
[ -f "$schema" ] || { echo "role-parity-test: no schema at $schema" >&2; exit 1; }
cat > "$fix/store-rows.sql" <<'EOF'
INSERT INTO epics (id, repository, title, approved, intent, care, approach, release_then, checks, phase, created, changed)
VALUES ('e1', 'orrery', 'Epic one', '', '', '', '', '', '[]', 'building', 1699990000, 1699990000),
    ('e2', 'orrery', 'Epic two', '', '', '', '', '', '[]', 'released', 1699990000, 1700000500),
    ('e3', 'orrery', 'Epic three', '', '', '', '', '', '[]', 'closed_shipped', 1699990000, 1700000500);
INSERT INTO epic_requirements (epic, position, id, text, evidence, kind, item)
VALUES ('e1', 1, 'R1', 'The parity lines hold.', 'Prose: the reader checks the lines by hand.', '',
        '{"capture":[],"judge":"judge","conclusion":"it works"}'),
    ('e2', 1, 'R9', 'Released.', 'Prose.', '', '{"judge":"ghost-released"}'),
    ('e3', 1, 'R8', 'Closed.', 'Prose.', '', '{"judge":"ghost-closed"}');
INSERT INTO epic_tasks (epic, seq, turn, title, deliverable, evidence)
VALUES ('e1', 1, 1, 'Task one', 'Deliver one.', '{"judge":"reviewer","conclusion":"done"}'),
    ('e1', 2, 2, 'Task two', 'Deliver two.', ''),
    ('e2', 1, 1, 'Task three', 'Deliver three.', '');
INSERT INTO epic_tasks (epic, seq, turn, title, deliverable, writer, additional_evidence)
VALUES ('e1', 3, 2, 'Task three', 'Several proofs.', 'astra-medium', '[{"judge":"judge"},{"judge":"reviewer"}]'),
    ('e1', 4, 2, 'Handed off', 'Keep the latest writer.', 'retired', '[]');
INSERT INTO epic_task_versions (epic, task, version, source, reason, created, writer)
VALUES ('e1', 4, 2, 'orchestrator', 'new choice', 1699990300, 'astra-medium');
INSERT INTO epic_task_versions (epic, task, version, source, reason, created, evidence)
VALUES ('e1', 2, 1, 'planner', 'first plan', 1699990100, NULL),
    ('e1', 2, 2, 'orchestrator', 'the judge is set', 1699990200, '{"judge":"reviewer","conclusion":"done"}'),
    ('e2', 1, 1, 'planner', 'released plan', 1699990300, '{"judge":"ghost-released-version","conclusion":"done"}');
INSERT INTO epic_gates (epic, position, name, argv, limit_seconds, needs, agent, must, must_not)
VALUES ('e1', 1, 'judge-gate', '[]', 600, '[]', 'judge', '', '');
INSERT INTO epic_reviewers (epic, position, name, enabled, stage, must, must_not, prompt, agent, model, tools, effort,
    limit_seconds, verify)
VALUES ('e1', 1, 'review', 1, 'review', '', '', '', 'orrery-reviewer-review', '', '', '', 600, 0);
INSERT INTO steps (id, agent, prompt, output_schema, workspace, revision, worktree, done_value, read_only, owned, gate,
    gate_limit, started, checks, result, status, end_value, reason, ended, agents)
VALUES ('s1', 'planner', 'p', '', '', '', '', '', TRUE, '', '', 0, 1699999000, '[]', '', 'ended', 'done', '', 1699999100, ''),
    ('s2', 'orrery-reviewer-review', 'p', '', '', '', '', '', TRUE, '', '', 0, 1700001000, '[]', '', 'running', '', '', 0,
        '{"orrery-reviewer-review":{"description":"orrery reviewer review","prompt":"Review."}}'),
    ('s3', 'planner', 'p', '', '', '', '', '', TRUE, '', '', 0, 1700001500, '[]', '', 'ended', 'done', '', 1700001600, ''),
    ('s4', 'planner', 'p', '', '', '', '', '', TRUE, '', '', 0, 1700001600, '[]', '', 'running', '', '', 0, ''),
    ('s5', 'judge', 'p', '', '', '', '', '', TRUE, '', '', 0, 1700001700, '[]', '', 'ended', 'failed',
        'judge: the return did not match its schema', 1700001750, ''),
    ('s6', 'judge', 'p', '', '', '', '', '', TRUE, '', '', 0, 1700001800, '[]', '', 'ended', 'gate_failed',
        'the gate ran past its limit', 1700001850, '');
EOF
cat > "$fix/ghost-rows.sql" <<'EOF'
INSERT INTO epic_tasks (epic, seq, turn, title, deliverable, writer, additional_evidence)
VALUES ('e1', 5, 2, 'Not eligible', 'Non-writer.', 'planner', '[{"judge":"missing-judge"}]');
INSERT INTO epic_task_versions (epic, task, version, source, reason, created, writer, state)
VALUES ('e1', 4, 3, 'orchestrator', 'unavailable', 1699990400, 'missing-writer', 'checking');
INSERT INTO epic_gates (epic, position, name, argv, limit_seconds, needs, agent, must, must_not)
VALUES ('e1', 2, 'ghost-gate', '[]', 600, '[]', 'ghost', '', '');
EOF

socket=$(mktemp -d /tmp/orrery-roles.XXXXXXXX)
export PGHOST="$socket" PGUSER=fixture PGDATA="$socket/data"
trap 'pg_ctl -w -m immediate stop >/dev/null 2>&1 || true; rm -rf "$socket" "$fix"' EXIT
initdb --no-locale -E UTF8 -U fixture --auth-local=trust --auth-host=reject >/dev/null
pg_ctl -o "-k $socket -h ''" -l "$socket/log" -w start >/dev/null

make_store() {
    local db=$1 name
    name=$(basename "$db" .db)
    shift
    createdb "$name"
    cat "$schema" "$@" | psql -Xq -v ON_ERROR_STOP=1 -d "$name"
    printf '{"Socket":"%s","Database":"%s","Reader":"fixture"}\n' "$socket" "$name" > "$db.postgres"
}
make_store "$fix/store.db" "$fix/store-rows.sql"
make_store "$fix/store-ghost.db" "$fix/store-rows.sql" "$fix/ghost-rows.sql"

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
    "in flight: judge of task 2 version 2 of epic e1 names reviewer; resolves to role reviewer" \
    "in flight: judge of task 3 proof 3 of epic e1 names reviewer; resolves to role reviewer" \
    "in flight: writer of task 3 of epic e1 names astra-medium; eligible" \
    "in flight: writer of task 4 of epic e1 names astra-medium; eligible" \
    "in flight: agent gate judge-gate of epic e1 names judge; resolves to role judge" \
    "in flight: agent reviewer review of epic e1 names orrery-reviewer-review; resolves to role orrery-reviewer-review (inline reviewer)" \
    "in flight: live step s2 names orrery-reviewer-review; resolves to role orrery-reviewer-review (inline reviewer)" \
    "in flight: live step s4 names planner; resolves to role planner"
expect "match: names of released and closed epics are not in flight" "$match_out" \
    none_have "$match_out" "ghost-"
expect "match: exits 0" "$match_out (exit $match_status)" test "$match_status" -eq 0
expect "match: the read leaves the store files unchanged" "$state_before" \
    test "$state_before" = "$state_after"

# The installed registry stands on its own after the switch. Neither a legacy
# roles.toml nor the interactive agents are needed to verify the step arguments.
run_registry() {
    out=$(env -i PATH="$PATH" HOME="$fix/empty-home" ORRERY_BIN="$fix/bin/orrery" ROLE_OUT="$1" \
        ROLE_DEFINITIONS="${2:-$config/role-definitions.toml}" ORRERY_STORE="$fix/store.db" "$script" 2>&1)
    status=$?
}
run_registry "$fix/roles-match.txt"
expect "registry alone: every role agrees with its step arguments" "$out (exit $status)" test "$status" -eq 0
expect "registry alone: checks model, effort, prompt, tools and director" "$out" \
    all_lines "$out" "planner model same" "planner effort same" "planner prompt same" "planner tools same" \
    "director defined with nothing set"
expect "registry alone: Codex keeps its native config, including an empty allow list" "$out" \
    all_lines "$out" "native model same" "native effort same" "native prompt same" "native tools same"
sed '/^  step: codex/s/"tools":\[\]/"tools":["StructuredOutput"]/' "$fix/roles-match.txt" > "$fix/roles-native-tools.txt"
run_registry "$fix/roles-native-tools.txt"
expect "registry alone: adding a Claude tool to the Codex role fails" "$out (exit $status)" test "$status" -ne 0
expect "registry alone: names the wrong native tool list" "$out" has_text "$out" 'native tools differs:'
sed 's/^  step: codex .*/  step: --effort medium --agents {"native":{"model":"gpt-5","effort":"medium","prompt":"Check the change.","tools":[],"disallowedTools":["Agent"]}} --agent native --strict-mcp-config/' \
    "$fix/roles-match.txt" > "$fix/roles-native-harness.txt"
run_registry "$fix/roles-native-harness.txt"
expect "registry alone: wrong harness fails even with identical fields" "$out (exit $status)" test "$status" -ne 0
expect "registry alone: names both harnesses" "$out" has_line "$out" 'native harness differs: role "claude", registry "codex"'
# A configured native Director must match both the registry and its session rendering.
sed '/^\[director\]$/,+1c\[director]\nharness = "codex"\nmodel = "gpt-6.3-astra"\neffort = "high"' \
    "$config/role-definitions.toml" > "$fix/director.toml"
sed '/^role director$/,/^  director:/c\role director\n  step: codex app-server config: {"harness":"codex","model":"gpt-6.3-astra","effort":"high"}\n  director: codex app-server config: {"harness":"codex","model":"gpt-6.3-astra","effort":"high"}' \
    "$fix/roles-match.txt" > "$fix/director.txt"
run_registry "$fix/director.txt" "$fix/director.toml"
expect "native Director: matches the registry" "$out (exit $status)" test "$status" -eq 0
sed '/^  director:/s/gpt-6.3-astra/gpt-5/' "$fix/director.txt" > "$fix/director-wrong.txt"
run_registry "$fix/director-wrong.txt" "$fix/director.toml"
expect "native Director: changing only the conversation model fails" "$out (exit $status)" test "$status" -ne 0
expect "native Director: reports the conversation mismatch" "$out" has_text "$out" 'director: Codex Director config differs'
# The session flag and the selected agent's JSON must agree, even if one still matches the registry.
sed 's/^  step: --effort high /  step: --effort low /' "$fix/roles-match.txt" > "$fix/roles-effort.txt"
run_registry "$fix/roles-effort.txt"
expect "registry alone: wrong session effort fails" "$out (exit $status)" test "$status" -ne 0
expect "registry alone: reports both effort values" "$out" \
    has_line "$out" 'planner --effort differs: step "low", agent "high"'
sed 's/^  step: --effort medium /  step: /' "$fix/roles-match.txt" > "$fix/roles-effort.txt"
run_registry "$fix/roles-effort.txt"
expect "registry alone: missing session effort fails" "$out (exit $status)" test "$status" -ne 0
expect "registry alone: identifies the missing flag" "$out" \
    has_line "$out" 'astra-medium --effort differs: step "", agent "medium"'
sed 's/^  step: --agents {"judge"/  step: --effort low --agents {"judge"/' "$fix/roles-match.txt" > "$fix/roles-effort.txt"
run_registry "$fix/roles-effort.txt"
expect "registry alone: unexpected session effort fails" "$out (exit $status)" test "$status" -ne 0
expect "registry alone: identifies the unexpected flag" "$out" \
    has_line "$out" 'judge --effort differs: step "low", agent ""'
sed 's/ --agent judge / --effort low --agent judge /' "$fix/roles-match.txt" > "$fix/roles-effort.txt"
run_registry "$fix/roles-effort.txt"
expect "registry alone: effort after --agents fails" "$out (exit $status)" test "$status" -ne 0
expect "registry alone: identifies the unexpected arguments" "$out" has_text "$out" 'judge: unexpected arguments after --agents'
sed 's/"effort":"high"/"effort":"low"/' "$fix/roles-match.txt" > "$fix/roles-effort.txt"
run_registry "$fix/roles-effort.txt"
expect "registry alone: agent effort drift fails with matching session flag" "$out (exit $status)" test "$status" -ne 0
expect "registry alone: compares agent effort against registry" "$out" \
    has_line "$out" 'planner effort differs: role "low", registry "high"'
run_registry "$fix/roles-model.txt"
expect "registry alone: model drift prints both values" "$out" \
    has_line "$out" 'planner model differs: role "sonnet", registry "opus"'
expect "registry alone: model drift fails" "$out (exit $status)" test "$status" -ne 0
sed 's/,"tools":\["StructuredOutput"\]//' "$fix/roles-match.txt" > "$fix/roles-tools.txt"
run_registry "$fix/roles-tools.txt"
expect "registry alone: losing an empty allow list fails" "$out (exit $status)" test "$status" -ne 0
expect "registry alone: names the mismatched tool list" "$out" has_text "$out" 'astra-medium tools differs:'
sed '/^role astra-medium$/,/^  director:/d' "$fix/roles-match.txt" > "$fix/roles-missing.txt"
run_registry "$fix/roles-missing.txt"
expect "registry alone: an unused missing profile fails" "$out (exit $status)" test "$status" -ne 0
expect "registry alone: names the missing profile" "$out" has_text "$out" 'astra-medium: no step arguments'

# Case 2: the planner's model differs from its agent file.
run_parity "$fix/roles-model.txt" "$fix/store.db"
expect "model differs: prints both values" "$out" \
    has_line "$out" "planner $agents/planner.md model differs: role \"sonnet\", agent file \"opus\""
expect "model differs: exits non-zero" "$out (exit $status)" test "$status" -ne 0

# Case 3: a name in flight that no role defines.
run_parity "$fix/roles-match.txt" "$fix/store-ghost.db"
expect "unresolved: a name in flight no role defines is printed as unresolved" "$out" \
    has_line "$out" "in flight: agent gate ghost-gate of epic e1 names ghost; unresolved"
expect "unresolved: writer eligibility, checking versions and additional judges" "$out" \
    all_lines "$out" "in flight: writer of task 5 of epic e1 names planner; not an eligible writer" \
    "in flight: checking writer of task 4 of epic e1 names missing-writer; not an eligible writer" \
    "in flight: judge of task 5 proof 2 of epic e1 names missing-judge; unresolved"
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

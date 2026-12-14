#!/usr/bin/env bash
# step-protocol.sh reports, read-only, whether the step protocol is live on the controller at the released commit. It
# takes no arguments. Run it on the controller from a checkout at the released commit:
#
#   scripts/verify/step-protocol.sh
#
# The released commit is the HEAD of this checkout (git rev-parse HEAD). The script reads and writes nothing but its
# output. It reads:
#
#   - The running build. The orreryd user unit is found, not named: it is the one active systemd user service whose
#     main process's executable is named orreryd, which holds when the unit starts orreryd through a wrapper that execs
#     it. The commit file two directories above that executable (share/orrery/commit, which flake.nix writes into each
#     build) names the build's commit, as after-release-precapture.sh reads it. The build must contain the released
#     commit, or the script stops.
#   - The step tools of the build. The orrery beside orreryd, in the same bin directory, is started as `orrery mcp
#     --step`. It is sent initialize on stdin and reads its reply; then it is sent notifications/initialized and
#     tools/list, and reads the tools/list reply. The names it lists are compared with R4's fourteen step-protocol tools.
#   - `orrery tool --help`, from the same build.
#   - The live store, opened read-only. Its path is the one orreryd reads (store.Path): the XDG_STATE_HOME in orreryd's
#     environment as orrery/orrery.db, else its HOME's .local/state/orrery/orrery.db. It reads three things:
#       - pending_work, the work a session waits on: its session, kind, work, event, started and ended (0 while it
#         runs). Its end is marked when a caller_events row holds its event under its session.
#       - steps, the step rows, with their end and their checks. A step's session is its steps.id. A missing return is
#         a failed "schema" check with the detail "$: missing return value", which the step loop keeps in steps.checks
#         each time it sends the round back or ends the step on it.
#       - the pending_work rows of each step, joined by session.
#     sqlite3 is found this way: the sqlite3 on PATH when there is one; otherwise the sqlite3 of the flake's nixpkgs,
#     run as `nix shell --inputs-from <checkout> nixpkgs#sqlite --command sqlite3`, which uses the nixpkgs revision the
#     checkout's flake.nix pins. The script stops with exit 2 when neither sqlite3 nor nix is on PATH, or when the
#     chosen command does not run.
#
# It prints the build and whether it contains the released commit, the tools the build lists against R4's fourteen,
# the output of orrery tool --help, the pending_work rows started at or after the release (the release starts no
# earlier than the released commit's committer time), each with its kind and whether its end is marked, and the steps
# started since then that a missing return sent back or that ended, without returning done, while pending work was open.
# A step is listed when it ended without returning done while one of its pending_work rows was open, or when it kept a
# missing return and one of its rows overlapped its run. A step that returned done is not listed, because a done
# return is never held (R6) and its work may end after it; it is printed apart, one line each, with the work that was
# open at its end. The step loop records no time for a send-back, so an overlap cannot say whether the row was open when
# the return was sent back. Each listed row prints its start and end, so the reader can tell.
#
# It exits 2 when it cannot read what it needs, or when the running build does not contain the released commit. It
# exits 1 when such a step exists, and 0 otherwise. A tool name that differs from R4's is printed, not a failure.

set -euo pipefail

die() {
	printf '%s\n' "$*" >&2
	exit 2
}

# prop prints the value of the systemctl property named by $1 from props.
prop() {
	printf '%s\n' "$props" | sed -n "s/^$1=//p"
}

# envOf prints the value of the variable named $1 in environ, the environment of orreryd.
envOf() {
	sed -n "s/^$1=//p" <<<"$environ"
}

# query runs the SQL in $1 against the store, read-only, and sets doc to its output, one JSON line.
query() {
	doc=$("${sqlite[@]}" -readonly "$db" "$1") || die "cannot read the store $db"
}

# contains succeeds when $1 is one of the rest of its arguments.
contains() {
	local want=$1 got
	shift
	for got in "$@"; do
		[[ $got == "$want" ]] && return 0
	done
	return 1
}

# answerTo reads the server's lines until one answers the request whose id is $1, and sets answer to that line.
answer=""
answerTo() {
	local line
	while IFS= read -r line <&"${MCP[0]}"; do
		if jq -e --argjson id "$1" '.id == $id' <<<"$line" >/dev/null 2>&1; then
			answer=$line
			return 0
		fi
	done
	return 1
}

if (($# != 0)); then
	die "usage: step-protocol.sh (no arguments)"
fi
for tool in git jq systemctl readlink tr sed; do
	command -v "$tool" >/dev/null 2>&1 || die "$tool is not on PATH"
done

repo=$(cd "$(dirname "$0")/../.." && pwd)
if command -v sqlite3 >/dev/null 2>&1; then
	sqlite=(sqlite3)
elif command -v nix >/dev/null 2>&1; then
	sqlite=(nix shell --inputs-from "$repo" nixpkgs#sqlite --command sqlite3)
else
	die "neither sqlite3 nor nix is on PATH: cannot read the store"
fi
sqliteVersion=$("${sqlite[@]}" --version 2>&1) || die "cannot run ${sqlite[*]}: $sqliteVersion"

released=$(git -C "$repo" rev-parse --verify HEAD) || die "$repo has no HEAD commit"
since=$(git -C "$repo" show -s --format=%ct "$released") || die "cannot read the committer time of $released"
[[ $since =~ ^[0-9]+$ ]] || die "the committer time of $released is '$since', not a unix time"
sinceText=$(jq -rn --argjson t "$since" '$t | todate')

found=()
foundPid=()
foundExe=()
while read -r unit _; do
	[[ $unit == *.service ]] || continue
	props=$(systemctl --user show --property=ActiveState --property=MainPID "$unit") || die "cannot read unit $unit"
	[[ $(prop ActiveState) == active ]] || continue
	pid=$(prop MainPID)
	[[ $pid =~ ^[1-9][0-9]*$ ]] || continue
	exe=$(readlink "/proc/$pid/exe" 2>/dev/null) || continue
	[[ ${exe##*/} == orreryd ]] || continue
	found+=("$unit")
	foundPid+=("$pid")
	foundExe+=("$exe")
done < <(systemctl --user list-units --type=service --plain --no-legend)
case ${#found[@]} in
0) die "no active systemd user service runs orreryd" ;;
1) unit=${found[0]} pid=${foundPid[0]} exe=${foundExe[0]} ;;
*) die "several active systemd user services run orreryd: ${found[*]}" ;;
esac

bin=$(dirname "$exe")
commitFile="$(dirname "$bin")/share/orrery/commit"
[[ -r $commitFile ]] || die "the build of $exe records no commit: $commitFile is not readable"
running=$(head -n 1 "$commitFile")
[[ $running =~ ^([0-9a-f]{40}|[0-9a-f]{64})$ ]] || die "$commitFile holds '$running', not a full commit id"
git -C "$repo" cat-file -e "$running^{commit}" 2>/dev/null ||
	die "this repository does not hold the running build $running"
git -C "$repo" merge-base --is-ancestor "$released" "$running" ||
	die "orreryd (pid $pid, unit $unit) runs build $running, which does not contain released commit $released"
printf 'orreryd (pid %s, unit %s) runs build %s, which contains the released commit %s\n' \
	"$pid" "$unit" "$running" "$released"
printf 'the release starts no earlier than %s, the released commit'\''s committer time\n' "$sinceText"

orrery="$bin/orrery"
[[ -x $orrery ]] || die "$orrery is not executable"

mcpInitialize='{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"step-protocol.sh","version":"0"}}}'
mcpInitialized='{"jsonrpc":"2.0","method":"notifications/initialized"}'
mcpList='{"jsonrpc":"2.0","id":2,"method":"tools/list"}'

coproc MCP { "$orrery" mcp --step; }
printf '%s\n' "$mcpInitialize" >&"${MCP[1]}"
answerTo 1 || die "orrery mcp --step sent no reply to initialize"
jq -e '.result' <<<"$answer" >/dev/null 2>&1 || die "orrery mcp --step refused initialize: $answer"
printf '%s\n' "$mcpInitialized" "$mcpList" >&"${MCP[1]}"
answerTo 2 || die "orrery mcp --step sent no reply to tools/list"
jq -e '.result.tools | type == "array"' <<<"$answer" >/dev/null 2>&1 || die "tools/list refused: $answer"
if jq -e '.result.nextCursor' <<<"$answer" >/dev/null 2>&1; then
	die "tools/list is paginated: this script reads one page"
fi
mcpIn=${MCP[1]}
exec {mcpIn}>&-
status=0
wait "$MCP_PID" || status=$?
((status == 0)) || die "orrery mcp --step exits $status"

r4=(step_start step_status step_result step_check step_list step_stop step_resume change_get plan_get proof_get plan_decide evidence_capture
	evidence_attach evidence_captures evidence_leave evidence_get evidence_list failure_get failure_list fleet_receipt_get machine_now machine_history command_metrics
	warden_board run_estimates)
mapfile -t served < <(jq -r '.result.tools[].name' <<<"$answer")
missing=()
for want in "${r4[@]}"; do
	contains "$want" "${served[@]}" || missing+=("$want")
done
extra=()
for got in "${served[@]}"; do
	contains "$got" "${r4[@]}" || extra+=("$got")
done
printf 'orrery mcp --step lists %d tool(s): %s\n' "${#served[@]}" "${served[*]}"
if ((${#missing[@]} == 0 && ${#extra[@]} == 0)); then
	printf 'the step tools match the delivery protocol\n'
else
	printf 'the step tools differ from the delivery protocol: R4 names but not listed %s; listed but not in R4 %s\n' \
		"${missing[*]:-none}" "${extra[*]:-none}"
fi

status=0
toolHelp=$("$orrery" tool --help 2>&1) || status=$?
((status == 0)) || die "orrery tool --help exits $status: $toolHelp"
printf 'orrery tool --help:\n%s\n' "$toolHelp"

environ=$(tr '\0' '\n' <"/proc/$pid/environ") || die "cannot read the environment of pid $pid"
stateHome=$(envOf XDG_STATE_HOME)
if [[ -n $stateHome ]]; then
	db=$stateHome/orrery/orrery.db
else
	home=$(envOf HOME)
	[[ -n $home ]] || die "orreryd (pid $pid) names neither XDG_STATE_HOME nor HOME: no store path"
	db=$home/.local/state/orrery/orrery.db
fi
[[ -r $db ]] || die "cannot read the store $db"
printf 'store: %s (read-only)\n' "$db"

sql="SELECT json_object(
  'pending', (SELECT json_group_array(json_object(
      'session', pw.session, 'kind', pw.kind, 'work', pw.work, 'started', pw.started, 'ended', pw.ended,
      'marked', EXISTS (SELECT 1 FROM caller_events ce WHERE ce.event = pw.event AND ce.session = pw.session)))
    FROM pending_work pw WHERE pw.started >= $since),
  'steps', (SELECT json_group_array(json_object(
      'id', st.id, 'agent', st.agent, 'started', st.started, 'ended', st.ended, 'status', st.status,
      'doneValue', st.done_value, 'checks', st.checks))
    FROM steps st WHERE st.started >= $since),
  'stepWork', (SELECT json_group_array(json_object(
      'session', pw.session, 'kind', pw.kind, 'work', pw.work, 'started', pw.started, 'ended', pw.ended))
    FROM pending_work pw WHERE pw.session IN (SELECT id FROM steps WHERE started >= $since)));"
query "$sql"

read -r -d '' pendingFilter <<'JQ' || true
def iso: if . > 0 then todate else "running" end;
(.pending // []) | sort_by(.started, .kind, .work)[]
| "  \(.kind) \(.work) for session \(.session): started \(.started | todate), ended \(.ended | iso), end marked \(if .marked == 1 then "yes" else "no" end)"
JQ
pendingCount=$(jq '(.pending // []) | length' <<<"$doc")
printf 'pending work started at or after the release: %d row(s)\n' "$pendingCount"
jq -r "$pendingFilter" <<<"$doc"

read -r -d '' flaggedFilter <<'JQ' || true
def returnMissing: (.checks | fromjson // [] | map(select(.name == "schema" and .ok == false and .detail == "$: missing return value")) | length) > 0;
(.steps // []) as $steps
| (.stepWork // []) as $work
| [ $steps[] as $s
    | ($s.ended) as $end
    | [ $work[] | select(.session == $s.id) ] as $mine
    | ($s.status == $s.doneValue) as $done
    | ($s | returnMissing) as $missing
    | [ $mine[] | select(.started <= (if $end > 0 then $end else infinite end)
        and (.ended == 0 or .ended > $s.started)) ] as $live
    | [ $mine[] | select($end > 0 and .started <= $end and (.ended == 0 or .ended > $end)) ] as $open
    | (($open | length) > 0 and ($done | not)) as $endedOpen
    | select(($missing and ($live | length) > 0) or $endedOpen)
    | { id: $s.id, agent: $s.agent, status: $s.status, started: $s.started, ended: $s.ended,
        missingReturn: $missing, endedWithOpen: $endedOpen, work: $live } ]
JQ
read -r -d '' flaggedLines <<'JQ' || true
def iso: if . > 0 then todate else "running" end;
.[] | "step \(.id) (agent \(.agent)): started \(.started | todate), ended \(.ended | iso), status \(.status)",
  (if .missingReturn and (.work | length) > 0 then "    a missing return was sent back while pending work overlapped the run (the send-back has no time)" else empty end),
  (if .endedWithOpen then "    the step ended without returning done while pending work was open" else empty end),
  (.work[] | "    work \(.kind) \(.work): started \(.started | todate), ended \(.ended | iso)")
JQ
read -r -d '' doneFilter <<'JQ' || true
(.steps // []) as $steps
| (.stepWork // []) as $work
| [ $steps[] as $s
    | ($s.ended) as $end
    | select($s.status == $s.doneValue and $end > 0)
    | [ $work[] | select(.session == $s.id and .started <= $end and (.ended == 0 or .ended > $end)) ] as $open
    | select(($open | length) > 0)
    | { id: $s.id, agent: $s.agent, work: $open } ]
JQ
read -r -d '' doneLines <<'JQ' || true
.[] | "step \(.id) (agent \(.agent)) returned done while its work ran, which R6 allows: \([.work[] | "\(.kind) \(.work)"] | join(", "))"
JQ
stepCount=$(jq '(.steps // []) | length' <<<"$doc")
flagged=$(jq -c "$flaggedFilter" <<<"$doc") || die "cannot read the steps of $db"
flaggedCount=$(jq 'length' <<<"$flagged")
printf 'steps started at or after the release: %d\n' "$stepCount"
jq -r "$flaggedLines" <<<"$flagged"

doneReturned=$(jq -c "$doneFilter" <<<"$doc") || die "cannot read the steps of $db"
printf 'steps since the release that returned done while their work ran (not a failure): %d\n' \
	"$(jq 'length' <<<"$doneReturned")"
jq -r "$doneLines" <<<"$doneReturned"

if ((flaggedCount > 0)); then
	printf 'FAIL: %d step(s) since the release were sent back for a missing return or ended without returning done while ' \
		"$flaggedCount"
	printf 'pending work was open\n'
	exit 1
fi
printf 'OK: no step since the release was sent back for a missing return or ended without returning done while '
printf 'pending work was open\n'

#!/usr/bin/env bash
# after-release-precapture.sh reports, read-only, whether a Requirement marked read after release was captured before its
# epic landed. Run it on the controller at the released commit:
#
#   scripts/verify/after-release-precapture.sh RELEASED_COMMIT ORRERYD_UNIT
#
# ORRERYD_UNIT is the systemd user unit that runs orreryd on the controller. The script reads and writes nothing but its
# output:
#
#   - The running build. The unit's main process names an executable, and the commit file two directories above that
#     executable (share/orrery/commit, which flake.nix writes into each build) names the build's commit, as orrery-deploy
#     update reads it. The build must contain RELEASED_COMMIT, or the script stops: the release has not reached this
#     controller.
#   - The epics orreryd stores, through the Epics service on sessions.sock, the socket beside the daemon socket that
#     ORRERY_SOCKET names, or else $XDG_RUNTIME_DIR/orrery/orreryd.sock. It speaks Connect JSON: Epics/ListEpics and
#     Epics/GetEpic.
#   - The evidence runs of each listed epic, through Evidence/ListEvidence.
#
# The release starts no earlier than the released commit's committer time, so the epics listed include every epic that
# started after the release. Listing an earlier epic only adds to the report: a run it holds before its landing is still
# a run before landing. An epic started when its first planner turn began, or, with no turn yet, when it left held (its
# phase_at while it is not held). An epic is listed when it started after the release and has a Requirement whose
# evidence item is marked read after release. Its landing is StoredEpic.landing, 0 until it has landed.
#
# It exits 1 when an evidence run of a marked Requirement started before its epic's landing, or before any landing while
# the epic has none. It exits 2 when it cannot read what it needs, or when the running build does not contain the released
# commit. Otherwise it exits 0. It says plainly when no listed epic has had a batch verified or landed, so that a judge
# can rule the check not yet.

set -euo pipefail

die() {
	printf '%s\n' "$*" >&2
	exit 2
}

# prop prints the value of the systemctl property named by $1 from props.
prop() {
	printf '%s\n' "$props" | sed -n "s/^$1=//p"
}

# rpc calls the Connect method $1 (SERVICE/METHOD) with the JSON body $2 on the sessions socket, and prints the reply.
rpc() {
	curl --fail --silent --show-error --unix-socket "$sessions" -H 'Content-Type: application/json' \
		-H 'Connect-Protocol-Version: 1' --data "$2" "http://orreryd/orrery.engine.v1.$1"
}

# summaryFilter keeps an epic, as an object, when it started after $since and has a marked Requirement. A started epic's
# start is its first planner turn's start; with no turn yet, a held epic has not started and one that is not held started
# when it left held. Every number is read from the JSON string protojson writes for an int64, or from a number.
read -r -d '' summaryFilter <<'JQ' || true
def num: (. // 0) | tonumber;
def firstTurn: [.turns[]? | select((.seq | num) == 1) | (.started | num)] | first // 0;
def started: (firstTurn) as $turn
  | if $turn > 0 then $turn
    elif (.phase // "") != "held" then (.phaseAt | num)
    else 0 end;
. as $epic
| ($epic | started) as $start
| [$epic.contract.requirements[]? | select(.item.afterRelease == true) | .id] as $marked
| ($epic.landing | num) as $landing
| select($start > $since and ($marked | length) > 0)
| {
    id: $id, phase: ($epic.phase // ""), started: $start, landing: $landing, landed: ($landing > 0),
    verified: ([$epic.nodes[]? | select(.kind == "integrate" and ((.output // "") | test("(^|\n)verification ")))]
      | length > 0),
    marked: $marked
  }
JQ

# reportFilter prints an epic's summary, then each marked Requirement with each of its evidence runs and its start. A run
# that started before its epic's landing, or before any landing while the epic has none, is marked VIOLATION.
read -r -d '' reportFilter <<'JQ' || true
def num: (. // 0) | tonumber;
def iso: if . > 0 then todate else "none" end;
. as $s
| "epic \($s.id): started \($s.started | iso) in phase \($s.phase), landing \($s.landing | iso), batch verified \(if $s.verified then "yes" else "no" end)",
  ($s.marked[] as $r
    | ([$runs[] | select(.item == $r)] | sort_by(.created | num)) as $mine
    | "  \($r): \($mine | length) evidence run(s)",
      ($mine[] | (.created | num) as $at
        | "    \(.id) at \(.revision) for \(.phase), started \($at | iso), \(.state)"
          + (if $at > 0 and ($s.landing == 0 or $at < $s.landing) then "; VIOLATION: started before its landing" else "" end)))
JQ

if [[ $# -ne 2 ]]; then
	die "usage: after-release-precapture.sh RELEASED_COMMIT ORRERYD_UNIT"
fi
for tool in git jq curl systemctl sed; do
	command -v "$tool" >/dev/null 2>&1 || die "$tool is not on PATH"
done

repo=$(cd "$(dirname "$0")/../.." && pwd)
released=$(git -C "$repo" rev-parse --verify --quiet --end-of-options "$1^{commit}") ||
	die "$1 is not a commit of $repo"
unit=$2

props=$(systemctl --user show --property=ActiveState --property=MainPID "$unit") ||
	die "cannot read unit $unit"
state=$(prop ActiveState)
pid=$(prop MainPID)
[[ $state == active ]] || die "unit $unit is $state, not active"
[[ $pid =~ ^[1-9][0-9]*$ ]] || die "unit $unit names no main process (MainPID $pid)"
exe=$(readlink "/proc/$pid/exe") || die "cannot read the executable of pid $pid"
commitFile="$(dirname "$(dirname "$exe")")/share/orrery/commit"
[[ -r $commitFile ]] || die "the build of $exe records no commit: $commitFile is not readable"
running=$(head -n 1 "$commitFile")
[[ $running =~ ^([0-9a-f]{40}|[0-9a-f]{64})$ ]] || die "$commitFile holds '$running', not a full commit id"
git -C "$repo" cat-file -e "$running^{commit}" 2>/dev/null ||
	die "this repository does not hold the running build $running"
if ! git -C "$repo" merge-base --is-ancestor "$released" "$running"; then
	die "orreryd (pid $pid, unit $unit) runs build $running, which does not contain released commit $released"
fi
printf 'orreryd (pid %s, unit %s) runs build %s, which contains the released commit %s\n' \
	"$pid" "$unit" "$running" "$released"

since=$(git -C "$repo" show -s --format=%ct "$released")
printf 'the release starts no earlier than %s, the released commit'\''s committer time\n' \
	"$(jq -rn --argjson t "$since" '$t | todate')"

if [[ -n ${ORRERY_SOCKET:-} ]]; then
	daemon=$ORRERY_SOCKET
elif [[ -n ${XDG_RUNTIME_DIR:-} ]]; then
	daemon=$XDG_RUNTIME_DIR/orrery/orreryd.sock
else
	die "no daemon socket: set ORRERY_SOCKET or XDG_RUNTIME_DIR"
fi
sessions="$(dirname "$daemon")/sessions.sock"

listing=$(rpc Epics/ListEpics '{}') || die "cannot list the epics of orreryd on $sessions"
mapfile -t ids < <(jq -r '.epics[]?.id' <<<"$listing")

listed=0
ready=0
violations=0
for id in "${ids[@]}"; do
	request=$(jq -nc --arg id "$id" '{id: $id}')
	epic=$(rpc Epics/GetEpic "$request" | jq -c '.epic') || die "cannot read epic $id"
	summary=$(jq -c --arg id "$id" --argjson since "$since" "$summaryFilter" <<<"$epic") ||
		die "cannot read epic $id"
	[[ -n $summary ]] || continue

	listed=$((listed + 1))
	if jq -e '.verified or .landed' <<<"$summary" >/dev/null; then
		ready=$((ready + 1))
	fi
	runsRequest=$(jq -nc --arg epic "$id" '{epic: $epic}')
	runs=$(rpc Evidence/ListEvidence "$runsRequest" | jq -c '.runs // []') ||
		die "cannot list the evidence of epic $id"
	report=$(jq -r --argjson runs "$runs" "$reportFilter" <<<"$summary") ||
		die "cannot report epic $id"
	printf '%s\n' "$report"
	violations=$((violations + $(grep -c 'VIOLATION:' <<<"$report" || true)))
done

printf 'epics started after the release with a Requirement marked read after release: %d\n' "$listed"
if ((ready == 0)); then
	printf 'not yet: no listed epic has had a batch verified or landed\n'
fi
if ((violations > 0)); then
	printf 'FAIL: %d evidence run(s) of a Requirement marked read after release started before its epic'\''s landing\n' \
		"$violations"
	exit 1
fi
printf 'OK: no evidence run of a Requirement marked read after release started before its epic'\''s landing\n'

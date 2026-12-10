#!/usr/bin/env bash
# clean-review.sh reports, read-only, whether a planner turn ran between the end of a clean review and its epic's conclude
# on the running system. Run it on the controller at the released commit, with no arguments:
#
#   scripts/verify/clean-review.sh
#
# It takes no arguments and reads and writes nothing but its output. The running build is the main process's executable
# of the orreryd user unit (orreryd.service, or ORRERYD_UNIT), and the share/orrery/commit file beside it names its
# commit. The released commit is the HEAD of the checkout this script runs from. It prints the running build's commit and
# stops with exit 2 when that build does not contain the released commit (git merge-base --is-ancestor).
#
# It checks that no planner turn (EpicTurn.started) falls after a clean review's end and at or before its epic's conclude.
# A clean review belongs to an epic that ended clean (StoredEpic.clean) and has no gap verdict, no confirmed finding and no
# correction round. Its end is the latest ended time of the steps the review names, read through Steps/StepStatus. Its
# conclude is phase_at while the epic is clean; once the phase has moved on, it is the earliest release run's time, an
# upper bound since release starts only after clean. Only the reviews that ended after the unit last started are checked.
# It exits 1 when there is any such turn, and says plainly when no such review exists yet.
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

# cleanReview prints the clean review of the epic named by $id, read from the GetEpic reply on stdin: its phase, its
# conclude, its turns and the steps its review names. It prints nothing for an epic that did not end clean with a clean
# review.
read -r -d '' cleanReview <<'JQ' || true
def num: (. // 0) | tonumber;
. as $epic
| select(($epic.clean // "") != "")
| select([$epic.ledger.verdicts[]? | select(.verdict == "gap")] | length == 0)
| select([$epic.ledger.findings[]? | select(.result == "confirmed")] | length == 0)
| select(($epic.ledger.rounds // []) | length == 0)
| {
    id: $id,
    conclude: (if ($epic.phase // "") == "clean" then ($epic.phaseAt | num)
      else ((([$epic.releases[]? | (.at | num) | select(. > 0)] | min) // ($epic.phaseAt | num))) end),
    turns: [$epic.turns[]? | {seq: (.seq | num), started: (.started | num)}],
    steps: ([$epic.ledger.verdicts[]?.step, $epic.ledger.findings[]?.step] | map(select(. != null and . != "")) | unique)
  }
JQ

# reportFilter prints the epic's review end and conclude, then each planner turn between them, as a VIOLATION, or that
# there is none. The review end and the conclude are passed as $reviewEnd and $concluded.
read -r -d '' reportFilter <<'JQ' || true
def iso: todate;
. as $review
| "epic \($review.id): review ended \($reviewEnd | iso), concluded \($concluded | iso)",
  ([$review.turns[] | select(.started > $reviewEnd and .started <= $concluded)] as $between
    | if ($between | length) == 0 then "  no planner turn between the review's end and conclude"
      else ($between[] | "  VIOLATION: planner turn \(.seq) started \(.started | iso), between the review's end and conclude") end)
JQ

if [[ $# -ne 0 ]]; then
	die "usage: clean-review.sh (takes no arguments)"
fi
for tool in git jq curl systemctl sed date; do
	command -v "$tool" >/dev/null 2>&1 || die "$tool is not on PATH"
done

repo=$(cd "$(dirname "$0")/../.." && pwd)
released=$(git -C "$repo" rev-parse --verify --quiet 'HEAD^{commit}') ||
	die "the checkout $repo has no HEAD commit"
unit=${ORRERYD_UNIT:-orreryd.service}

props=$(systemctl --user show --property=ActiveState --property=MainPID \
	--property=ExecMainStartTimestamp --property=ActiveEnterTimestamp "$unit") ||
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

started=$(prop ExecMainStartTimestamp)
[[ -n $started ]] || started=$(prop ActiveEnterTimestamp)
[[ -n $started ]] || die "unit $unit records no start time"
since=$(date -d "$started" +%s) || die "cannot read the start time of unit $unit: $started"
printf 'orreryd last started at %s\n' "$(jq -rn --argjson t "$since" '$t | todate')"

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

kept=0
violations=0
for id in "${ids[@]}"; do
	request=$(jq -nc --arg id "$id" '{id: $id}')
	epic=$(rpc Epics/GetEpic "$request" | jq -c '.epic // {}') || die "cannot read epic $id"
	review=$(jq -c --arg id "$id" "$cleanReview" <<<"$epic") || die "cannot read the review of epic $id"
	[[ -n $review ]] || continue

	end=0
	mapfile -t steps < <(jq -r '.steps[]' <<<"$review")
	for step in "${steps[@]}"; do
		stepRequest=$(jq -nc --arg id "$step" '{id: $id}')
		ended=$(rpc Steps/StepStatus "$stepRequest" | jq -r '.step.ended // "0"') ||
			die "cannot read step $step of epic $id"
		[[ $ended =~ ^[0-9]+$ ]] || die "step $step of epic $id has no ended time: '$ended'"
		if ((ended > end)); then
			end=$ended
		fi
	done
	((end > 0)) || die "the clean review of epic $id names no ended step"

	conclude=$(jq -r '.conclude' <<<"$review")
	if ! [[ $conclude =~ ^[0-9]+$ ]] || ((conclude == 0)); then
		die "cannot read when epic $id concluded: '$conclude'"
	fi
	((end > since)) || continue

	kept=$((kept + 1))
	report=$(jq -r --argjson reviewEnd "$end" --argjson concluded "$conclude" "$reportFilter" <<<"$review") ||
		die "cannot report epic $id"
	printf '%s\n' "$report"
	violations=$((violations + $(grep -c 'VIOLATION:' <<<"$report" || true)))
done

if ((kept == 0)); then
	printf 'not yet: no epic ended clean with a clean review since orreryd last started\n'
	exit 0
fi
printf 'clean reviews that ended since orreryd last started: %d\n' "$kept"
if ((violations > 0)); then
	printf 'FAIL: %d planner turn(s) between a clean review'\''s end and its epic'\''s conclude\n' "$violations"
	exit 1
fi
printf 'OK: no planner turn between a clean review'\''s end and its epic'\''s conclude\n'

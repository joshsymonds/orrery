#!/usr/bin/env bash
# parks-to-planner.sh reports, read-only, whether a park of class branch, ref_move or orchestrator still opens a park
# question on the running system, and how many park questions the start closed. Run it on the controller at the released
# commit, with no arguments:
#
#   scripts/verify/parks-to-planner.sh
#
# It takes no arguments and reads and writes nothing but its output. The running build is the main process's executable
# of the orreryd user unit (orreryd.service, or ORRERYD_UNIT), and the share/orrery/commit file beside it names its
# commit. The released commit is the HEAD of the checkout this script runs from. It prints the running build's commit and
# stops with exit 2 when that build does not contain the released commit (git merge-base --is-ancestor).
#
# It reads the epics through orrery.engine.v1.Epics on sessions.sock, the socket beside the daemon socket that
# ORRERY_SOCKET names, or else $XDG_RUNTIME_DIR/orrery/orreryd.sock: ListEpics, then GetEpic for each epic. It prints each
# open, unescalated park question (label park, asked by no turn) of an epic whose park class is branch, ref_move or
# orchestrator, and exits 1 when there is any, since the start hands those parks on and closes their questions. It then
# prints the count of park questions the start closed: the overtaken decisions whose reason is the start pass's fixed
# text, for the planner and for the steerer.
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

# The whys the start pass writes into the overtaken decisions of the park questions it closes (RehomeParkQuestions).
readonly plannerWhy='the planner now answers a park of that class'
readonly steererWhy='the steerer is now told of such a park'

# openParks prints each open, unescalated park question of the epic named by $id whose park class is branch, ref_move or
# orchestrator, read from the GetEpic reply on stdin.
read -r -d '' openParks <<'JQ' || true
def num: (. // 0) | tonumber;
. as $epic
| select($epic.parkClass == "branch" or $epic.parkClass == "ref_move" or $epic.parkClass == "orchestrator")
| $epic.questions[]?
| select(.state == "open" and .label == "park" and (.turn | num) == 0 and (.escalated | num) == 0)
| "\($id): \(.id) is open and unescalated for a park of class \($epic.parkClass): \(($epic.parked // "") | split("\n")[0])"
JQ

# closedBy prints how many overtaken decisions of the epic on stdin close with the planner's why and with the steerer's.
read -r -d '' closedBy <<'JQ' || true
def closedWith($why): [.decisions[]?
  | select((.id // "") | startswith("overtaken:"))
  | select((.text // "") | endswith("closed as overtaken: " + $why + "."))] | length;
"\(closedWith($planner)) \(closedWith($steerer))"
JQ

if [[ $# -ne 0 ]]; then
	die "usage: parks-to-planner.sh (takes no arguments)"
fi
for tool in git jq curl systemctl sed; do
	command -v "$tool" >/dev/null 2>&1 || die "$tool is not on PATH"
done

repo=$(cd "$(dirname "$0")/../.." && pwd)
released=$(git -C "$repo" rev-parse --verify --quiet 'HEAD^{commit}') ||
	die "the checkout $repo has no HEAD commit"
unit=${ORRERYD_UNIT:-orreryd.service}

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

open=0
plannerClosed=0
steererClosed=0
for id in "${ids[@]}"; do
	request=$(jq -nc --arg id "$id" '{id: $id}')
	epic=$(rpc Epics/GetEpic "$request" | jq -c '.epic') || die "cannot read epic $id"

	parks=$(jq -r --arg id "$id" "$openParks" <<<"$epic") || die "cannot read the park questions of epic $id"
	if [[ -n $parks ]]; then
		printf '%s\n' "$parks"
		open=$((open + $(wc -l <<<"$parks")))
	fi

	closed=$(jq -r --arg planner "$plannerWhy" --arg steerer "$steererWhy" "$closedBy" <<<"$epic") ||
		die "cannot count the park questions the start closed in epic $id"
	read -r planner steerer <<<"$closed"
	plannerClosed=$((plannerClosed + planner))
	steererClosed=$((steererClosed + steerer))
done

printf 'park questions the start closed: %d handed to the planner (branch, ref_move), %d to the steerer (orchestrator)\n' \
	"$plannerClosed" "$steererClosed"
if ((open > 0)); then
	printf 'FAIL: %d open, unescalated park question(s) of class branch, ref_move or orchestrator\n' "$open"
	exit 1
fi
printf 'OK: no open, unescalated park question of class branch, ref_move or orchestrator\n'

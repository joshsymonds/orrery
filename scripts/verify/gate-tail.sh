#!/usr/bin/env bash
# gate-tail.sh reads Orrery's gate runs after a release and prints how its check gates ran on the orrery-gate boxes: the
# slot each waited for, how long it ran apart from that wait, its exit, whether it was killed or ended at the hang guard,
# and its five longest tests. It is read-only: it writes no file and no store row. The release's last step runs it on the
# controller, with no arguments:
#
#   scripts/verify/gate-tail.sh
#
# The running build is found as scripts/verify/after-release-precapture.sh finds it: the main process of the user unit
# orreryd.service names an executable, and the commit file two directories above it (share/orrery/commit, which flake.nix
# writes into each build) names the build's commit. The released commit is the commit of the oldest v* tag, in that
# build's history, that holds the newest commit that changed scripts/verify/gate-tail.sh in that history. Box runs record
# their tests only from the release in which scripts/gate-remote.sh passes ORRERY_GATE_REPORT to the command on the box.
# The newest change to this script ships in that same release, so the window opens at the first release whose box runs
# write a report, and box runs before it record no tests and must not be counted. A build whose history has no such tag
# has not had the release: the script says so and exits 2.
#
# The runs come from `orrery runs`, the listing of every run, and `orrery runs show ID` for each run that is one of:
#   - a check: a node check whose command has the word check or remote-check (`just remote-check`, `just check`);
#   - a check_changed: a step gate whose command has the word check-changed (`just remote just check-changed`).
# A run counts only when its revision contains the released commit. The others are counted apart and not shown.
#
# A run whose machine is not an orrery-gate box fell back to this machine: it is listed apart, and the fallback runs that
# ended at the hang guard are named. A check_changed run whose kept output shows that it ran android-test (the line just
# echoes `nix develop .#android -c gradle`) is listed apart with its count. A run on a box is shown with:
#   - its slot wait, from the kept output's line "gate-remote: took <class> slot N of M on HOST after Xs". Without that
#     line the wait is unknown, and the whole duration counts as apart from the wait.
#   - its exit: the run's own, or else the kept output's "<command> exited S after Ys" line.
#   - its hang guard: whether its kept output holds "panic: test timed out after".
#   - its five longest tests, from its recorded report, which `orrery runs show` prints longest first.
# A field `orrery runs show` does not print is printed as unavailable.
#
# Fewer than 10 check or 30 check_changed runs at the released commit is reported as not yet.
#
# It exits 0 when it reads what it needs. It exits 2 when it cannot read what it needs, or when the running build does not
# contain the released commit. ORRERY_GATE_TAIL_PROC stands in for /proc, and only the test sets it.

set -euo pipefail

die() {
	printf '%s\n' "$*" >&2
	exit 2
}

if [[ $# -ne 0 ]]; then
	die "usage: gate-tail.sh (it takes no arguments)"
fi
for tool in git awk sed systemctl orrery; do
	command -v "$tool" >/dev/null 2>&1 || die "$tool is not on PATH"
done

repo=$(cd "$(dirname "$0")/../.." && pwd)
unit=orreryd.service
proc=${ORRERY_GATE_TAIL_PROC:-/proc}

# The running build.
props=$(systemctl --user show --property=ActiveState --property=MainPID "$unit") || die "cannot read unit $unit"
prop() {
	printf '%s\n' "$props" | sed -n "s/^$1=//p"
}
state=$(prop ActiveState)
pid=$(prop MainPID)
[[ $state == active ]] || die "unit $unit is $state, not active"
[[ $pid =~ ^[1-9][0-9]*$ ]] || die "unit $unit names no main process (MainPID $pid)"
exe=$(readlink "$proc/$pid/exe") || die "cannot read the executable of pid $pid"
commitFile="$(dirname "$(dirname "$exe")")/share/orrery/commit"
[[ -r $commitFile ]] || die "the build of $exe records no commit: $commitFile is not readable"
running=$(head -n 1 "$commitFile")
[[ $running =~ ^([0-9a-f]{40}|[0-9a-f]{64})$ ]] || die "$commitFile holds '$running', not a full commit id"
git -C "$repo" cat-file -e "$running^{commit}" 2>/dev/null ||
	die "this repository does not hold the running build $running"

# The released commit: the commit of the oldest v* tag that holds the newest commit that changed this script, in the
# running build's history. Box runs record their tests only from the release in which scripts/gate-remote.sh passes
# ORRERY_GATE_REPORT to the command on the box. The newest change to this script ships in that same release, so the
# window opens at the first release whose box runs write a report; box runs before it record no tests and must not be
# counted. The commit that first added this script is not the anchor: it lands during the releasing epic's own work, so
# runs of that epic's branches hold it before anything is released.
newest=$(git -C "$repo" log -1 --format=%H "$running" -- scripts/verify/gate-tail.sh) ||
	die "cannot read the history of build $running"
if [[ -z $newest ]]; then
	die "orreryd (pid $pid, unit $unit) runs build $running, which does not contain the released commit: its history has no commit that changed scripts/verify/gate-tail.sh, so the release has not reached this controller"
fi
tags=$(git -C "$repo" tag --list 'v*' --contains "$newest" --merged "$running" --sort=v:refname) ||
	die "cannot read the release tags of build $running"
tag=${tags%%$'\n'*}
if [[ -z $tag ]]; then
	die "orreryd (pid $pid, unit $unit) runs build $running, which does not contain the released commit: no v* tag in its history holds $newest, the newest commit that changed scripts/verify/gate-tail.sh"
fi
released=$(git -C "$repo" rev-parse "$tag^{commit}") || die "cannot read the commit of tag $tag"
printf 'orreryd (pid %s, unit %s) runs build %s, which contains the released commit %s (tag %s)\n' \
	"$pid" "$unit" "$running" "$released" "$tag"

# contains_released reports whether revision $1 is a commit of this repository whose history holds the released commit.
contains_released() {
	[[ $1 =~ ^([0-9a-f]{40}|[0-9a-f]{64})$ ]] || return 1
	git -C "$repo" merge-base --is-ancestor "$released" "$1" 2>/dev/null
}

# field prints the value of the field KEY of the run `orrery runs show` printed, which is $show, or a dash when it has none.
field() {
	awk -v key="$1" 'index($0, key " ") == 1 { print substr($0, length(key) + 2); found = 1; exit }
		END { if (!found) print "-" }' <<<"$show"
}

# known prints a field's value, or unavailable for the dash `orrery runs show` prints for a field the run lacks.
known() {
	if [[ $1 == - ]]; then
		printf 'unavailable'
	else
		printf '%s' "$1"
	fi
}

# seconds prints the seconds a Go duration such as 1h2m3.5s, 250ms or 1.5µs lasts, and fails when it is not one.
seconds() {
	local text=${1//µ/u}
	awk -v text="$text" 'BEGIN {
		rest = text; total = 0; n = 0
		while (rest != "") {
			if (match(rest, /^[0-9]+(\.[0-9]+)?/) == 0) exit 1
			num = substr(rest, 1, RLENGTH) + 0
			rest = substr(rest, RLENGTH + 1)
			if (match(rest, /^(ns|us|ms|s|m|h)/) == 0) exit 1
			unit = substr(rest, 1, RLENGTH)
			rest = substr(rest, RLENGTH + 1)
			total += num * (unit == "ns" ? 1e-9 : unit == "us" ? 1e-6 : unit == "ms" ? 1e-3 : unit == "s" ? 1 : unit == "m" ? 60 : 3600)
			n++
		}
		if (n == 0) exit 1
		printf "%.3f\n", total
	}'
}

# The runs: the node checks and step gates of the listing, each read with show.
listing=$(orrery runs) || die "cannot list the runs: orrery runs failed"
ids=$(awk '/^[0-9]+ (node check|step gate) /{ print $1 }' <<<"$listing")
mapfile -t idList <<<"$ids"

groups=()  # box, android or fallback, per counted run
classes=() # check or check_changed, per counted run
blocks=()  # the run's lines as the report prints them, per counted run
hangs=()   # the fallback runs that ended at the hang guard
other_check=0
other_check_changed=0
for id in "${idList[@]}"; do
	[[ -n $id ]] || continue
	show=$(orrery runs show "$id") || die "cannot read run $id"

	kind=$(field kind)
	words=" $(field command) "
	class=""
	case $kind in
	"node check")
		if [[ $words == *" check "* || $words == *" remote-check "* ]]; then class=check; fi
		;;
	"step gate")
		if [[ $words == *" check-changed "* ]]; then class=check_changed; fi
		;;
	esac
	[[ -n $class ]] || continue

	if ! contains_released "$(field revision)"; then
		if [[ $class == check ]]; then
			other_check=$((other_check + 1))
		else
			other_check_changed=$((other_check_changed + 1))
		fi
		continue
	fi

	machine=$(field machine)
	duration=$(field duration)
	killed=$(field killed)
	exitCode=$(field exit)
	output=$(field output)
	haveOutput=no
	if [[ $output != - && -r $output ]]; then
		haveOutput=yes
	fi

	waitSeconds=""
	hang=-
	if [[ $haveOutput == yes ]]; then
		waitSeconds=$(sed -n -E 's/^.* took (full-check|light-check) slot [0-9]+ of [0-9]+ on .* after ([0-9]+)s$/\2/p' "$output" | tail -n 1)
		if [[ $exitCode == - ]]; then
			exitCode=$(sed -n -E 's/^.* exited (-?[0-9]+) after [0-9]+s.*$/\1/p' "$output" | tail -n 1)
			[[ -n $exitCode ]] || exitCode=-
		fi
		hang=no
		if grep -qF 'panic: test timed out after' "$output"; then
			hang=yes
		fi
	fi
	waitText=unknown
	if [[ -n $waitSeconds ]]; then
		waitText="${waitSeconds}s"
	fi

	secs=""
	if [[ $duration != - ]]; then
		secs=$(seconds "$duration") || secs=""
	fi
	apart=unavailable
	if [[ -n $secs ]]; then
		apart=$(awk -v d="$secs" -v w="${waitSeconds:-0}" 'BEGIN { x = d - w; if (x < 0) x = 0; printf "%.1fs", x }')
	fi

	tests=$(awk '/^tests [0-9]+$/ { on = 1; next } on && n < 5 { print; n++ }' <<<"$show")

	group=fallback
	case $machine in
	orrery-gate/*) group=box ;;
	esac
	if [[ $group == box && $class == check_changed && $haveOutput == yes ]] &&
		grep -qF 'nix develop .#android -c gradle' "$output"; then
		group=android
	fi
	if [[ $group == fallback && $hang == yes ]]; then
		hangs+=("$id")
	fi

	block=$({
		printf 'run %s\n' "$id"
		printf '  kind: %s (%s)\n' "$kind" "$class"
		printf '  duration: %s\n' "$(known "$duration")"
		printf '  machine: %s\n' "$(known "$machine")"
		printf '  slot wait: %s\n' "$waitText"
		printf '  time apart from the wait: %s\n' "$apart"
		printf '  exit: %s\n' "$(known "$exitCode")"
		printf '  killed: %s\n' "$(known "$killed")"
		printf '  hang guard: %s\n' "$(known "$hang")"
		if [[ -z $tests ]]; then
			printf '  longest tests: none recorded\n'
		else
			printf '  longest tests:\n'
			while IFS= read -r test; do
				printf '    %s\n' "$test"
			done <<<"$tests"
		fi
	})

	groups+=("$group")
	classes+=("$class")
	blocks+=("$block")
done

# tally counts the counted runs of group $2 with class $1, or with any class when $1 is empty.
tally() {
	local i n=0
	for i in "${!groups[@]}"; do
		if [[ ${groups[i]} != "$2" ]]; then
			continue
		fi
		if [[ -z $1 || ${classes[i]} == "$1" ]]; then
			n=$((n + 1))
		fi
	done
	printf '%d' "$n"
}

# list prints the blocks of group $1, in the order the listing gave them.
list() {
	local i
	for i in "${!groups[@]}"; do
		if [[ ${groups[i]} == "$1" ]]; then
			printf '%s\n' "${blocks[i]}"
		fi
	done
}

for class in check check_changed; do
	need=10
	if [[ $class == check_changed ]]; then
		need=30
	fi
	box=$(tally "$class" box)
	android=$(tally "$class" android)
	fallback=$(tally "$class" fallback)
	total=$((box + android + fallback))
	if ((total < need)); then
		state="not yet, $total run(s) at the released commit ($need needed)"
	else
		state="$total run(s) at the released commit"
	fi
	printf '%s: %s; %d on an orrery-gate box, %d ran android-test, %d fallback\n' \
		"$class" "$state" "$box" "$android" "$fallback"
done
printf 'not counted, at revisions without the released commit: check %d, check_changed %d\n' \
	"$other_check" "$other_check_changed"

hangText=none
if ((${#hangs[@]} > 0)); then
	hangText=""
	for h in "${hangs[@]}"; do
		hangText+="${hangText:+, }$h"
	done
fi

if ((${#blocks[@]} == 0)); then
	printf 'no check or check_changed run at the released commit\n'
fi
printf '\norrery-gate box runs: %d\n' "$(tally "" box)"
list box
printf '\nfallback runs (not on an orrery-gate box): %d; ended at the hang guard: %s\n' "$(tally "" fallback)" "$hangText"
list fallback
printf '\ncheck_changed runs that ran android-test: %d\n' "$(tally "" android)"
list android

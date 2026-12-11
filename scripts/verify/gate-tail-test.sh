#!/usr/bin/env bash
#
# Tests scripts/verify/gate-tail.sh against a fixture repository, and a stub systemctl and orrery on PATH. The fixture
# holds the release commit, a running build that contains it, and a revision that does not. The stub orrery prints the
# fixture's listing and runs, and the stub systemctl names the unit's main process, which the test points at a fixture
# build through ORRERY_GATE_TAIL_PROC. No box, network, clock or wait is involved.
#
# Usage: scripts/verify/gate-tail-test.sh   (exits 0 when every case passes)

set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d /tmp/orrery-gate-tail-test.XXXXXX)
trap 'rm -rf "$work"' EXIT

fail() {
	printf 'gate-tail-test: FAIL %s\n' "$*" >&2
	exit 1
}

pass() {
	printf 'gate-tail-test: PASS %s\n' "$1"
}

# expect CASE WANT GOT fails the case unless GOT is WANT.
expect() {
	if [[ $3 != "$2" ]]; then
		printf 'want:\n%s\ngot:\n%s\n' "$2" "$3" >&2
		fail "$1"
	fi
}

# contains CASE TEXT NEEDLE fails the case unless TEXT holds NEEDLE.
contains() {
	if [[ $2 != *"$3"* ]]; then
		printf 'want a line holding:\n%s\ngot:\n%s\n' "$3" "$2" >&2
		fail "$1"
	fi
}

# block_of OUTPUT ID prints run ID's block: its header and the indented lines under it.
block_of() {
	awk -v id="$2" '$0 == "run " id { on = 1; print; next } on && /^  / { print; next } on { exit }' <<<"$1"
}

# section_of OUTPUT ID prints the heading of the section run ID's block is under.
section_of() {
	awk -v id="$2" '/^[^ ]/ && !/^run / { heading = $0 } $0 == "run " id { print heading; exit }' <<<"$1"
}

# The fixture repository: a base; the epic's commit that adds the script; a later commit of the epic, before its
# release; the release commit, tagged v0.0.1; a commit that changes the script after that release; the release commit
# that holds the change, tagged v0.0.2; a later build; and a revision off the base that lacks the release. The script
# is copied in as the release would have it.
fix=$work/repo
git init -q "$fix"
gitc() {
	git -C "$fix" -c user.name=gate-tail-test -c user.email=gate-tail-test@example.invalid -c commit.gpgSign=false \
		-c tag.gpgSign=false "$@"
}
echo base >"$fix/README"
gitc add README
gitc commit -q -m base
old=$(gitc rev-parse HEAD)
mkdir -p "$fix/scripts/verify"
cp "$here/gate-tail.sh" "$fix/scripts/verify/gate-tail.sh"
chmod +x "$fix/scripts/verify/gate-tail.sh"
gitc add scripts/verify/gate-tail.sh
gitc commit -q -m "task: gate-tail reads the gate runs"
echo pre >"$fix/PRE"
gitc add PRE
gitc commit -q -m "task: before the release"
pre=$(gitc rev-parse HEAD)
echo release >"$fix/RELEASE"
gitc add RELEASE
gitc commit -q -m "release candidate"
gitc tag -a v0.0.1 -m release
printf '# A change to the script after the first release.\n' >>"$fix/scripts/verify/gate-tail.sh"
gitc add scripts/verify/gate-tail.sh
gitc commit -q -m "task: gate-tail changes after the first release"
change=$(gitc rev-parse HEAD)
echo release2 >"$fix/RELEASE2"
gitc add RELEASE2
gitc commit -q -m "release candidate 2"
released=$(gitc rev-parse HEAD)
gitc tag -a v0.0.2 -m release
echo later >"$fix/NOTES"
gitc add NOTES
gitc commit -q -m later
built=$(gitc rev-parse HEAD)
other=$(gitc commit-tree "$(gitc rev-parse "$old^{tree}")" -p "$old" -m other)

# The running build: its executable is a fixture file, found through the fake process table as pid 4242.
build=$work/build
proc=$work/proc
mkdir -p "$build/bin" "$build/share/orrery" "$proc/4242"
: >"$build/bin/orreryd"
ln -s "$build/bin/orreryd" "$proc/4242/exe"
set_build() {
	printf '%s\n' "$1" >"$build/share/orrery/commit"
}
set_build "$built"

# The stubs. systemctl reports the unit active with pid 4242. orrery prints the listing and the runs of
# $GATE_TAIL_TEST_DATA.
stub=$work/stub
mkdir -p "$stub"
cat >"$stub/systemctl" <<'EOF'
#!/usr/bin/env bash
# The stub of the user manager: orreryd.service is active, and its main process is pid 4242.
printf 'ActiveState=active\nMainPID=4242\n'
EOF
cat >"$stub/orrery" <<'EOF'
#!/usr/bin/env bash
# The stub of orrery: `orrery runs` prints the fixture's listing, `orrery runs show ID` the fixture's run ID.
case "$*" in
"runs") cat "$GATE_TAIL_TEST_DATA/list" ;;
"runs show "*) cat "$GATE_TAIL_TEST_DATA/show-${3:?}" ;;
*) echo "stub orrery: unexpected arguments: $*" >&2; exit 9 ;;
esac
EOF
chmod +x "$stub/systemctl" "$stub/orrery"

# show_run ID KIND MACHINE REVISION DURATION EXIT KILLED OUTPUT GATE COMMAND [TESTS] prints a run as `orrery runs show`
# prints it. TESTS holds one test per line, longest first.
show_run() {
	local id=$1 kind=$2 machine=$3 revision=$4 duration=$5 exitCode=$6 killed=$7 output=$8 gate=$9 command=${10}
	local tests=${11:-} count
	count=$(awk 'NF { n++ } END { print n + 0 }' <<<"$tests")
	printf 'run %s\n' "$id"
	printf 'kind %s\n' "$kind"
	printf 'repository %s\n' "$fix"
	printf 'epic -\ntask -\nstep -\n'
	printf 'gate %s\n' "$gate"
	printf 'round 1\nhost ultraviolet\n'
	printf 'command %s\n' "$command"
	printf 'command key %s\n' "$command"
	printf 'workspace %s\n' "$fix"
	printf 'revision %s\n' "$revision"
	printf 'started 2026-12-08T10:00:00Z\nended 2026-12-08T10:10:00Z\n'
	printf 'duration %s\n' "$duration"
	printf 'exit %s\nkilled %s\n' "$exitCode" "$killed"
	printf 'cpu usec -\npeak bytes -\nhost load start -\nhost load end -\n'
	printf 'machine %s\nmachine instance -\nmachine load start -\nmachine load end -\n' "$machine"
	printf 'output %s\n' "$output"
	printf 'tests %s\n' "$count"
	if [[ -n $tests ]]; then
		printf '%s\n' "$tests"
	fi
}

# tail_run ARGS runs the fixture's gate-tail.sh on the data directory $data, and sets out (stdout and stderr) and rc.
tail_run() {
	rc=0
	out=$(GATE_TAIL_TEST_DATA=$data PATH="$stub:$PATH" ORRERY_GATE_TAIL_PROC="$proc" \
		"$fix/scripts/verify/gate-tail.sh" "$@" 2>&1) || rc=$?
}

# The main fixture. Seven tests each, so the five longest are the ones shown.
data=$work/main
mkdir -p "$data"
longest=$(printf '%s\n' \
	"1m2.5s pass ./internal/a TestSlowest" \
	"50s pass ./internal/b TestSecond" \
	"40s pass ./internal/c TestThird" \
	"30.5s fail ./internal/d TestFourth" \
	"20s pass ./internal/e TestFifth" \
	"10s pass ./internal/f TestSixth" \
	"1s pass ./internal/g TestSeventh")
printf '%s\n' \
	"gate-remote: took full-check slot 2 of 3 on orrery-gate-abc after 65s" \
	"gate-remote: just check exited 0 after 605s on orrery-gate-abc" >"$data/out-1"
printf '%s\n' \
	"gate-remote: took light-check slot 1 of 2 on orrery-gate-abc after 0s" \
	"gate-remote: scripts/gate-remote.sh just check-changed exited 1 after 240s on orrery-gate-abc" >"$data/out-2"
printf '%s\n' \
	"gate-remote: just check exited 0 after 120s on orrery-gate-abc" >"$data/out-3"
printf '%s\n' \
	"gate-remote: took light-check slot 2 of 2 on orrery-gate-xyz after 30s" \
	"nix develop .#android -c gradle -p android assembleDebug lintDebug test" \
	"gate-remote: scripts/gate-remote.sh just check-changed exited 0 after 900s on orrery-gate-xyz" >"$data/out-4"
printf '%s\n' \
	"gate-remote: running just check here" \
	"panic: test timed out after 20m0s" >"$data/out-5"
printf '%s\n' \
	"gate-remote: running just check-changed here" \
	"gate-remote: just check-changed exited 0 after 180s here" >"$data/out-6"
{
	printf '%s\n' "$fix"
	printf '%s\n' "1 node check 2026-12-08T10:10:00Z 10m5.5s 0 orrery-gate/64 scripts/gate-remote.sh just check"
	printf '%s\n' "2 step gate 2026-12-08T10:10:00Z 4m0s 1 orrery-gate/16 scripts/gate-remote.sh just check-changed"
	printf '%s\n' "3 node check 2026-12-08T10:10:00Z 2m0s 0 orrery-gate/64 scripts/gate-remote.sh just check"
	printf '%s\n' "4 step gate 2026-12-08T10:10:00Z 15m0s 0 orrery-gate/16 scripts/gate-remote.sh just check-changed"
	printf '%s\n' "5 node check 2026-12-08T10:10:00Z 20m0s - ultraviolet/16 scripts/gate-remote.sh just check"
	printf '%s\n' "6 step gate 2026-12-08T10:10:00Z 3m0s 0 vermissian/12 scripts/gate-remote.sh just check-changed"
	printf '%s\n' "7 node check 2026-12-08T10:10:00Z 1m0s 0 orrery-gate/64 scripts/gate-remote.sh just check"
	printf '%s\n' "8 capture 2026-12-08T10:10:00Z 1m0s 0 orrery-gate/64 scripts/evidence.sh"
	printf '%s\n' "9 node check 2026-12-08T10:10:00Z 30m0s 143 orrery-gate/64 scripts/gate-remote.sh just check"
	printf '%s\n' "10 node check 2026-12-08T10:10:00Z 30m0s 143 orrery-gate/64 scripts/gate-remote.sh just check"
} >"$data/list"
show_run 1 "node check" "orrery-gate/64" "$built" "10m5.5s" 0 false "$data/out-1" - \
	"scripts/gate-remote.sh just check" "$longest" >"$data/show-1"
show_run 2 "step gate" "orrery-gate/16" "$built" "4m0s" 1 false "$data/out-2" check_changed \
	"scripts/gate-remote.sh just check-changed" "$longest" >"$data/show-2"
show_run 3 "node check" "orrery-gate/64" "$built" "2m0s" 0 false "$data/out-3" - \
	"scripts/gate-remote.sh just check" >"$data/show-3"
show_run 4 "step gate" "orrery-gate/16" "$built" "15m0s" 0 false "$data/out-4" check_changed \
	"scripts/gate-remote.sh just check-changed" >"$data/show-4"
show_run 5 "node check" "ultraviolet/16" "$built" "20m0s" - true "$data/out-5" - \
	"scripts/gate-remote.sh just check" >"$data/show-5"
show_run 6 "step gate" "vermissian/12" "$built" "3m0s" 0 false "$data/out-6" check_changed \
	"scripts/gate-remote.sh just check-changed" "5s pass ./internal/h TestOne" >"$data/show-6"
show_run 7 "node check" "orrery-gate/64" "$other" "1m0s" 0 false - - \
	"scripts/gate-remote.sh just check" >"$data/show-7"
show_run 9 "node check" "orrery-gate/64" "$pre" "30m0s" 143 true - - \
	"scripts/gate-remote.sh just check" >"$data/show-9"
show_run 10 "node check" "orrery-gate/64" "$change" "30m0s" 143 true - - \
	"scripts/gate-remote.sh just check" >"$data/show-10"

# The box runs, one of each kind, each with its five longest tests and no more.
tail_run
[[ $rc -eq 0 ]] || fail "no-argument run: exit $rc: $out"
header="orreryd (pid 4242, unit orreryd.service) runs build $built, which contains the released commit $released (tag v0.0.2)"
contains "box runs: build header" "$out" "$header"
want=$(cat <<'EOF'
run 1
  kind: node check (check)
  duration: 10m5.5s
  machine: orrery-gate/64
  slot wait: 65s
  time apart from the wait: 540.5s
  exit: 0
  killed: false
  hang guard: no
  longest tests:
    1m2.5s pass ./internal/a TestSlowest
    50s pass ./internal/b TestSecond
    40s pass ./internal/c TestThird
    30.5s fail ./internal/d TestFourth
    20s pass ./internal/e TestFifth
EOF
)
expect "box runs: check run 1" "$want" "$(block_of "$out" 1)"
want=$(cat <<'EOF'
run 2
  kind: step gate (check_changed)
  duration: 4m0s
  machine: orrery-gate/16
  slot wait: 0s
  time apart from the wait: 240.0s
  exit: 1
  killed: false
  hang guard: no
  longest tests:
    1m2.5s pass ./internal/a TestSlowest
    50s pass ./internal/b TestSecond
    40s pass ./internal/c TestThird
    30.5s fail ./internal/d TestFourth
    20s pass ./internal/e TestFifth
EOF
)
expect "box runs: check_changed run 2" "$want" "$(block_of "$out" 2)"
pass "box check and check_changed runs listed with id, kind, machine, slot wait, time apart, exit, killed, hang guard and their five longest tests"

# A run whose kept output has no slot line: its wait is unknown and its whole duration counts.
want=$(cat <<'EOF'
run 3
  kind: node check (check)
  duration: 2m0s
  machine: orrery-gate/64
  slot wait: unknown
  time apart from the wait: 120.0s
  exit: 0
  killed: false
  hang guard: no
  longest tests: none recorded
EOF
)
expect "no slot line: run 3" "$want" "$(block_of "$out" 3)"
pass "a run with no slot line shows its slot wait as unknown and counts its whole duration"

# Runs that fell back, and check_changed runs that ran android-test, are listed apart with their counts; the fallback
# run that ended at the hang guard is named.
contains "listed apart: box heading" "$out" "orrery-gate box runs: 3"
contains "listed apart: fallback heading" "$out" \
	"fallback runs (not on an orrery-gate box): 2; ended at the hang guard: 5"
contains "listed apart: android heading" "$out" "check_changed runs that ran android-test: 1"
expect "listed apart: run 4 under android-test" "check_changed runs that ran android-test: 1" "$(section_of "$out" 4)"
expect "listed apart: run 5 under fallback" \
	"fallback runs (not on an orrery-gate box): 2; ended at the hang guard: 5" "$(section_of "$out" 5)"
expect "listed apart: run 6 under fallback" \
	"fallback runs (not on an orrery-gate box): 2; ended at the hang guard: 5" "$(section_of "$out" 6)"
expect "listed apart: run 1 on a box" "orrery-gate box runs: 3" "$(section_of "$out" 1)"
want=$(cat <<'EOF'
run 5
  kind: node check (check)
  duration: 20m0s
  machine: ultraviolet/16
  slot wait: unknown
  time apart from the wait: 1200.0s
  exit: unavailable
  killed: true
  hang guard: yes
  longest tests: none recorded
EOF
)
expect "fallback hang guard: run 5" "$want" "$(block_of "$out" 5)"
want=$(cat <<'EOF'
run 4
  kind: step gate (check_changed)
  duration: 15m0s
  machine: orrery-gate/16
  slot wait: 30s
  time apart from the wait: 870.0s
  exit: 0
  killed: false
  hang guard: no
  longest tests: none recorded
EOF
)
expect "android-test: run 4" "$want" "$(block_of "$out" 4)"
pass "fallback runs and check_changed runs that ran android-test listed apart with their counts, and the fallback run that ended at the hang guard named"

# The run at a revision without the released commit is not counted, and not shown.
if [[ $out == *"run 7"* ]]; then
	fail "other revision: run 7 is shown"
fi
contains "other revision: count" "$out" "not counted, at revisions without the released commit: check 3, check_changed 0"
pass "a run at a revision that does not contain the released commit is not counted"

# A run of the releasing epic's own branch, after the commit that added the script but before the release, is not
# counted: the released commit is the release tag's, not the adding commit.
if [[ $out == *"run 9"* ]]; then
	fail "pre-release revision: run 9 is shown"
fi
contains "pre-release revision: tag named" "$out" "(tag v0.0.2)"
pass "a run of the releasing epic's branch before its release tag is not counted"

# A run after the first release tag but before the tag over the script's newest change is not counted: its revision
# holds v0.0.1, so the first release tag would have counted it, but not v0.0.2, the tag that holds the change.
if [[ $out == *"run 10"* ]]; then
	fail "between tags: run 10 is shown"
fi
pass "a run after an earlier release tag but before the tag that holds the script's newest change is not counted"

# Fewer than 10 check and 30 check_changed runs are reported as not yet.
contains "not yet: check" "$out" "check: not yet, 3 run(s) at the released commit (10 needed)"
contains "not yet: check_changed" "$out" "check_changed: not yet, 3 run(s) at the released commit (30 needed)"
pass "fewer than 10 check and 30 check_changed runs are reported as not yet"

# A running build without the released commit is reported and exits non-zero.
set_build "$old"
tail_run
set_build "$built"
if [[ $rc -eq 0 ]]; then
	fail "build without the release: exit 0"
fi
contains "build without the release: named" "$out" "does not contain the released commit"
pass "a running build that does not contain the released commit is reported and exits non-zero"

# A running build that holds the script's newest change but no release tag over it has not had the release either.
set_build "$change"
tail_run
set_build "$built"
if [[ $rc -eq 0 ]]; then
	fail "build before the release tag: exit 0"
fi
contains "build before the release tag: named" "$out" "no v* tag in its history holds"
pass "a running build that holds the script but no release tag is reported and exits non-zero"

# The script reads no argument and changes no file.
snapshot() {
	find "$fix" "$build" "$data" -type f -print0 | sort -z | xargs -0 sha256sum
}
before=$(snapshot)
tail_run
expect "no-argument run exits 0" "0" "$rc"
expect "no-argument run changes no file" "$before" "$(snapshot)"
pass "the script, run with no arguments, changes no file"

tail_run extra
if [[ $rc -ne 2 ]]; then
	fail "argument run: exit $rc, want 2: $out"
fi
contains "argument run: usage" "$out" "usage: gate-tail.sh"
pass "an argument is refused with the usage"

// Package project is the tiny synthetic Go project a delivery journey asks Orrery to change. Every file is fixed here,
// so a journey never reads host configuration. The module, journey.local/greeting, is a program that prints
// greeting(). greeting.go is seeded with a defect, returning "before" where TestGreeting expects "hello", and Fixed is
// the greeting.go the writer leaves.
//
// The project carries its own Orrery configuration and the scripts it names: the pinned command environment, the check
// gate, a publication to its private origin and a proofproject/v1 reporter that proves the named test. Every script
// first records its invocation under $HOME/journey-effects (scripts/record-effect.sh), so a journey can tell what ran,
// where and with which environment.
package project

import _ "embed" // proofReport

// proofReport is the reporter's Go source. It lives under testdata so the Orrery module never builds it.
//
//go:embed testdata/proofreport/main.go
var proofReport string

// Files returns the project's files by slash-separated path relative to its root, in a new map on every call. A file
// whose content starts with "#!" is an executable script, and every other file is not.
func Files() map[string]string {
	return map[string]string{
		"go.mod":                      goMod,
		"main.go":                     mainGo,
		"greeting.go":                 seeded,
		"greeting_test.go":            greetingTest,
		".orrery/project.toml":        projectTOML,
		".orrery/proofs.toml":         proofsTOML,
		".orrery/proof-stages.toml":   proofStagesTOML,
		"scripts/record-effect.sh":    recordEffect,
		"scripts/command-env":         commandEnv,
		"scripts/check":               check,
		"scripts/publish":             publish,
		"scripts/proof":               proofScript,
		"scripts/proofreport/main.go": proofReport,
	}
}

// Fixed is greeting.go as the writer leaves it: greeting returns "hello", which TestGreeting expects.
const Fixed = `package main

// greeting returns the line the program prints.
func greeting() string {
	return "hello"
}
`

// seeded is greeting.go with the defect TestGreeting catches.
const seeded = `package main

// greeting returns the line the program prints.
func greeting() string {
	return "before"
}
`

// goMod requires no module, since a journey's world is offline.
const goMod = `module journey.local/greeting

go 1.24
`

const mainGo = `// Command greeting prints its greeting.
package main

import "fmt"

func main() {
	fmt.Println(greeting())
}
`

const greetingTest = `package main

import "testing"

func TestGreeting(t *testing.T) {
	if got := greeting(); got != "hello" {
		t.Errorf("greeting() = %q, want %q", got, "hello")
	}
}
`

// projectTOML gives the check gate a limit no engine default or other limit here shares, so a journey can tell where
// it takes effect.
const projectTOML = `# The greeting project's Orrery configuration. Every command is a script in this repository, and the release reaches
# only the repository's own origin.

[release]
then = "origin's main and its published branch each contain the released commit."

# orreryd starts each release command and proof recipe as this argv followed by the command's own.
[release.commands]
env = ["scripts/command-env"]

[[release.steps]]
step = "1 Fast-forward origin's main to the release candidate and push it, never forced."
target = "origin, branch main"
undo = "Push a revert of the change to main."
kind = "push-main"
branch = "main"

[[release.steps]]
step = "2 Publish the release candidate as origin's published branch by a fast-forward push, never forced."
target = "origin, branch published"
undo = "Push a revert of the change to published."
kind = "command"
run = ["scripts/command-env", "scripts/publish", "run", "{candidate}"]
check = ["scripts/command-env", "scripts/publish", "check", "{candidate}"]
limit = 120

[gates.check]
argv = ["scripts/check"]
limit = 437
note = "Every Go test in the module, run afresh. TestGreeting fails until greeting() returns hello."
`

const proofsTOML = `# The greeting project's reviewed proof. scripts/proof answers proofproject/v1 exchanges from the reviewed worktree. A
# member's selector names the Go test in the recipe's package that witnesses it.
version = 1

[[recipes]]
id = "greeting"
directory = "."
argv = ["scripts/proof", "run", "greeting"]
discovery = [{kind="go", argv=["scripts/proof", "discover", "greeting"], format="proofproject/v1", required=true}]
inputs = [
  {kind="selection", name="base", required=true},
  {kind="tree", name="candidate", required=true},
  {kind="toolchain", name="go", required=true},
]
members = [{id="greeting-test", selector="TestGreeting"}]

[[recipes]]
id="claims"
directory="."
argv=["scripts/proof","run","claims"]
discovery=[{kind="claim", argv=["scripts/proof","discover","claims"], format="proofproject/v1", required=true}]
inputs=[
 {kind="external", name="accepted claim authority and witnesses", required=true},
 {kind="selection", name="base", required=true},
 {kind="tree", name="candidate", required=true},
 {kind="toolchain", name="go", required=true},
]
members=[{id="accepted-claim",selector="accepted-claim"}]

[[obligations]]
id="accepted-claim"
recipe="claims"
scope={required=true,phases=["claim","red","green"]}
witnesses=[{id="accepted-claim",member="accepted-claim",assertion="accepted-claim"}]

[[obligations]]
id = "greeting-test"
recipe = "greeting"
scope = {required=true, phases=["check"]}
witnesses = [{id="greeting-test", member="greeting-test", assertion="TestGreeting passes: greeting() returns hello"}]
`

const proofStagesTOML = `# The greeting proof is due at each check gate of a task and its green candidate, and again at release and
# fulfillment.
version = 1

[[bindings]]
stage = "task"
gate = "check"
scope = {required=true, phases=["check","claim"]}

[[bindings]]
stage = "task-gate"
gate = "check"
scope = {required=true, phases=["check","claim"]}

[[bindings]]
stage = "green"
gate = "check"
scope = {required=true, phases=["check","claim"]}

[[bindings]]
stage = "release"
scope = {required=true, phases=["check","claim"]}

[[bindings]]
stage = "fulfillment"
scope = {required=true, phases=["check","claim"]}

[[bindings]]
stage="task-baseline"
scope={required=true,phases=["red"]}

[[bindings]]
stage="task-witness"
scope={required=true,phases=["red"]}

[[bindings]]
stage="task-candidate"
scope={required=true,phases=["green"]}

[[bindings]]
stage="integration"
scope={required=true,phases=["check","claim"]}

[[bindings]]
stage="conflict"
scope={required=true,phases=["check","claim"]}

[[bindings]]
stage="integrate"
scope={required=true,phases=["check","claim"]}

[[bindings]]
stage="round"
scope={required=true,phases=["check","claim"]}

[[bindings]]
stage="take_main"
scope={required=true,phases=["check","claim"]}
`

// recordEffect is sourced by every script before it does anything else.
const recordEffect = `# Records this invocation as one new file under $HOME/journey-effects: NUL-terminated records of each argv element
# from $0 on (argv=), the working directory (dir=) and each environment variable (env=). When the parent process is
# ` + "`orrery holder`" + `, parent= records name it as orrery and holder, followed by --gate-limit and its value when the
# holder's own flags, before its --, give one. Nothing else of the parent's argv is recorded.
mkdir -p "$HOME/journey-effects"
mapfile -d '' -t effect_parent <"/proc/$PPID/cmdline"
effect_holder=()
if ((${#effect_parent[@]} > 1)) && [[ ${effect_parent[0]##*/} == orrery && ${effect_parent[1]} == holder ]]; then
	effect_holder=(orrery holder)
	for ((effect_i = 2; effect_i + 1 < ${#effect_parent[@]}; effect_i++)); do
		case ${effect_parent[effect_i]} in
		--) break ;;
		--gate-limit)
			effect_holder+=(--gate-limit "${effect_parent[effect_i + 1]}")
			break
			;;
		esac
	done
fi
{
	printf 'argv=%s\0' "${0#"$PWD"/}" "$@"
	printf 'dir=%s\0' "$PWD"
	env -0 | sed -z 's/^/env=/'
	if ((${#effect_holder[@]} > 0)); then
		printf 'parent=%s\0' "${effect_holder[@]}"
	fi
} >"$(mktemp "$HOME/journey-effects/XXXXXXXXXX")"
unset effect_parent effect_holder effect_i
`

const commandEnv = `#!/usr/bin/env bash
# The pinned command environment. The proof runner prepends this script to each discovery
# and proof command. Release steps explicitly invoke this wrapper. It sets the marker that
# the proof reporter requires, and runs the command in its place.
set -euo pipefail
. "${BASH_SOURCE[0]%/*}/record-effect.sh"
if (($# == 0)); then
	echo "usage: command-env COMMAND [ARG...]" >&2
	exit 2
fi
export GREETING_COMMAND_ENV=reviewed
exec "$@"
`

const check = `#!/usr/bin/env bash
# The check gate: every Go test in the module, run afresh.
set -euo pipefail
. "${BASH_SOURCE[0]%/*}/record-effect.sh"
exec go test -count=1 ./...
`

const publish = `#!/usr/bin/env bash
# The release's publication. "publish run CANDIDATE" pushes the candidate to origin's published branch, and
# "publish check CANDIDATE" holds once that branch contains the candidate. The push is never forced, so a later
# publication is never moved back.
set -euo pipefail
. "${BASH_SOURCE[0]%/*}/record-effect.sh"
if (($# != 2)); then
	echo "usage: publish run|check CANDIDATE" >&2
	exit 2
fi
candidate=$(git rev-parse --verify --end-of-options "$2^{commit}")
case $1 in
run)
	git push -q origin "$candidate:refs/heads/published"
	;;
check)
	git fetch -q --no-tags origin refs/heads/published
	git merge-base --is-ancestor "$candidate" FETCH_HEAD
	;;
*)
	echo "publish: unknown action $1" >&2
	exit 2
	;;
esac
`

const proofScript = `#!/usr/bin/env bash
# The proof reporter. "proof discover|run RECIPE" answers one proofproject/v1 exchange, the request on stdin and the
# result on stdout, by the Go reporter in scripts/proofreport. orreryd runs it from the reviewed worktree. -trimpath
# lets every worktree share one cached build of the reporter.
set -euo pipefail
. "${BASH_SOURCE[0]%/*}/record-effect.sh"
exec go run -trimpath ./scripts/proofreport "$@"
`

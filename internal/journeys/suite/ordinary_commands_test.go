package suite

import (
	"context"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"

	"github.com/joshsymonds/orrery/internal/journeys"
)

// countTests checks the test processes beneath captures, recipe wrappers,
// gates and the fresh checkout observer. Each entry counts one go test.
func countTests(sc journeys.Scenario) journeys.Scenario {
	return countGoWork(sc, map[string]int{"direct": 3, "recipe": 4, "gate": 1, "checkout": 1})
}

func countGoWork(sc journeys.Scenario, want map[string]int) journeys.Scenario {
	const name = "go-test-invocations"
	sc.Required = append(sc.Required, name)
	setup, cleanup := sc.Setup, sc.Cleanup
	var record journeys.Recorder
	sc.Setup = func(ctx context.Context, rec journeys.Recorder) error {
		record = rec
		if err := installGoCounter(); err != nil {
			return err
		}
		return setup(ctx, rec)
	}
	sc.Cleanup = func(ctx context.Context) error {
		closing := cleanup(ctx)
		return errors.Join(closing, collectGoTests(record))
	}
	verify := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		got := map[string]int{}
		for _, e := range events {
			if e.Source == "go-tests" && e.Kind == journeys.Command {
				got[e.Name]++
			}
		}
		return append(verify(events), journeys.Check{Name: name, Pass: maps.Equal(got, want)})
	}
	return sc
}

const testInvocations = "/work/test-invocations"

// Each go test records itself before exec. A kind counts only for its exact
// argv, argument by argument, and its command environment: the reporter's
// member run and claim capture under the project command environment, and the
// direct capture, gates and fresh checkout without it. A direct capture
// needs the holder's run info and no Warden reservation. Reported gates
// also require their corresponding report path and run-info file. Any other go test is
// unknown. No paths, arguments or environment values leave the world.
const countGo = `#!/usr/bin/env bash
set -euo pipefail
if [[ ${1:-} == run && ( ${3:-} == ./scripts/proofreport || ${3:-} == ./cmd/proofreport ) ]]; then
    shift
    exec /work/bin/real-go run -exec /work/bin/count-recipe "$@"
fi
if [[ ${1:-} == test ]]; then
    invoked=("$@")
    is() {
        (($# == ${#invoked[@]})) || return 1
        local i=0 arg
        for arg; do
            [[ ${invoked[i]} == "$arg" ]] || return 1
            i=$((i + 1))
        done
    }
    capture=(test -count=1 -v -run '^TestGreeting$' .)
    farewell=(-count=1 -v -run '^TestFarewell$' .)
    kind=unknown
    if [[ ${GREETING_COMMAND_ENV-} == reviewed ]]; then
        if is "${capture[@]}" || is test -count=1 -json -run '^(TestGreeting)$' .; then
            kind=recipe
        elif is test "${farewell[@]}"; then
            kind=farewell-recipe
        elif is test -count=1 -v -run '^TestReady$' .; then
            kind=ready-recipe
        elif is test -count=1 -v -run '^TestNonEmpty$' .; then
            kind=control-recipe
        elif is test -count=1 -v -run '^Example$' .; then
            kind=example
        fi
    elif [[ ! -v GREETING_COMMAND_ENV ]]; then
        if is "${capture[@]}" && [[ -n ${ORRERY_RUN_INFO-} && ! -v ORRERY_GATE_HOLDER_ID ]]; then
            kind=direct
        elif [[ -n ${ORRERY_RUN_INFO-} && ! -v ORRERY_GATE_HOLDER_ID ]] && is test -count=1 -v -run '^TestNonEmpty$' .; then
            kind=control
        elif [[ -n ${ORRERY_RUN_INFO-} && ! -v ORRERY_GATE_HOLDER_ID ]] && is test -count=1 -v -run '^TestReady$' .; then
            kind=ready
        elif is test -overlay=greeting-overlay.json "${capture[@]:1}" && [[ -n ${ORRERY_RUN_INFO-} && ! -v ORRERY_GATE_HOLDER_ID ]]; then
            kind=greeting-capture
        elif is test "${farewell[@]}"; then
            kind=farewell-reproduction
        elif is test -overlay=farewell-overlay.json "${farewell[@]}"; then
            kind=farewell-capture
        elif [[ -n ${ORRERY_RUN_INFO-} && ! -v ORRERY_GATE_HOLDER_ID ]] && is test -count=1 -v -run '^TestAccounting$' .; then
            kind=accounting-base
        elif [[ -n ${ORRERY_RUN_INFO-} && ! -v ORRERY_GATE_HOLDER_ID && ${2:-} == -overlay=*-overlay.json ]]; then
            for file in daily weekly report accounting; do
                if is test "-overlay=$file-overlay.json" -count=1 -v -run "^Test${file^}$" .; then
                    kind=$file-capture
                fi
            done
            for file in routed moved quiet; do
                if is test "-overlay=$file-overlay.json" -count=1 -v -run '^TestDiagnostic$' .; then
                    kind=$file-capture
                fi
            done
        elif is test -count=1 ./...; then
            kind=gate
        elif [[ -n ${ORRERY_RUN_INFO-} ]]; then
            if is test -count=1 -json -exec ./scripts/time-test ./... && [[ ${ORRERY_GATE_REPORT-} == test-artifacts/check.json ]]; then
                kind=whole
            elif is test -count=1 -json -covermode=atomic -coverpkg=./... -coverprofile=test-artifacts/coverage -exec ./scripts/time-test ./... && [[ ${ORRERY_GATE_REPORT-} == test-artifacts/check.json ]]; then
                kind=coverage
            elif is test -count=1 -json -exec ./scripts/time-test . && [[ ${ORRERY_GATE_REPORT-} == test-artifacts/check-changed.json ]]; then
                kind=changed
            fi
        elif is test -count=1 -json . && [[ $PWD == /work/home/released-*/checkout ]]; then
            kind=checkout
        fi
    fi
    printf '%s' "$kind" >"$(mktemp /work/test-invocations/XXXXXXXXXX)"
    # A world requests candidate and exit observations by making the directory.
    # Preserve the gate's actual output and status, including a failed go test.
    if [[ $kind == gate && -d /work/gate-results ]]; then
        [[ -n ${ORRERY_RUN_INFO-} ]]
        head=$(git rev-parse --verify HEAD)
        before=$(git status --porcelain --untracked-files=all)
        [[ -z $before ]]
        code=0
        /work/bin/real-go "$@" || code=$?
        after=$(git status --porcelain --untracked-files=all)
        [[ -z $after && $(git rev-parse --verify HEAD) == "$head" ]]
        printf '%s %d' "$head" "$code" >"$(mktemp /work/gate-results/XXXXXXXXXX)"
        exit "$code"
    fi
fi
exec /work/bin/real-go "$@"
`

func installGoCounter() error {
	bin, err := exec.LookPath("go")
	if err != nil {
		return err
	}
	if err := os.Mkdir(testInvocations, 0700); err != nil {
		return err
	}
	if err := os.Symlink(bin, "/work/bin/real-go"); err != nil {
		return err
	}
	// go run can prepend its own toolchain to PATH. Restore the observer
	// at the reporter boundary without changing the command or its input.
	const reporter = `#!/usr/bin/env bash
set -euo pipefail
export PATH="/work/bin:$PATH"
exec "$@"
`
	if err := os.WriteFile("/work/bin/count-recipe", []byte(reporter), 0700); err != nil {
		return err
	}
	return os.WriteFile("/work/bin/go", []byte(countGo), 0700)
}

func collectGoTests(rec journeys.Recorder) error {
	entries, err := os.ReadDir(testInvocations)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		file := filepath.Join(testInvocations, entry.Name())
		if !entry.Type().IsRegular() {
			return errors.New("invalid test invocation")
		}
		raw, readErr := os.ReadFile(file)
		if readErr != nil {
			return readErr
		}
		kind := string(raw)
		if !slices.Contains(
			[]string{
				"recipe",
				"gate",
				"direct",
				"control", "control-recipe", "ready", "ready-recipe",
				"checkout",
				"whole",
				"coverage",
				"changed",
				"farewell-recipe",
				"farewell-reproduction",
				"farewell-capture",
				"greeting-capture",
				"accounting-base",
				"example",
				"daily-capture",
				"weekly-capture",
				"report-capture",
				"accounting-capture",
				"routed-capture",
				"moved-capture",
				"quiet-capture",
			},
			kind,
		) {
			kind = "unknown"
		}
		rec.Emit(journeys.Event{Source: "go-tests", Kind: journeys.Command, Name: kind})
	}
	return nil
}

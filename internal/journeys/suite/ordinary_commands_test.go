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
func countTests(sc journeys.Scenario, captures, recipes int) journeys.Scenario {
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
		want := map[string]int{"direct": captures, "recipe": recipes, "gate": 1, "checkout": 1}
		return append(verify(events), journeys.Check{Name: name, Pass: maps.Equal(got, want)})
	}
	return sc
}

const testInvocations = "/work/test-invocations"

// Each go test records itself before exec. The project command environment
// distinguishes a proof recipe's child from an identical direct capture.
// No paths, arguments or environment values leave the world.
const countGo = `#!/usr/bin/env bash
set -euo pipefail
if [[ ${1:-} == run && ${3:-} == ./scripts/proofreport ]]; then
    shift
    exec /work/bin/real-go run -exec /work/bin/count-recipe "$@"
fi
if [[ ${1:-} == test ]]; then
    kind=unknown
    case "$*" in
        "test -count=1 -json .") [[ "$PWD" == /work/home/released-*/checkout ]] && kind=checkout ;;
        "test -count=1 ./...") kind=gate ;;
        "test -count=1 -v -run ^TestGreeting$ .") kind=direct ;;
    esac
    if [[ ${GREETING_COMMAND_ENV:-} == reviewed ]]; then
        kind=recipe
    fi
    printf '%s' "$kind" >"$(mktemp /work/test-invocations/XXXXXXXXXX)"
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
		if !slices.Contains([]string{"recipe", "gate", "direct", "checkout"}, kind) {
			kind = "unknown"
		}
		rec.Emit(journeys.Event{Source: "go-tests", Kind: journeys.Command, Name: kind})
	}
	return nil
}

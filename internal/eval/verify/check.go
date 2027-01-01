// Package verify checks engineering patches with hidden, offline Go tests.
package verify

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"

	"github.com/joshsymonds/vada/internal/eval/bench"
)

// Result reports the two candidate gates independently. Both are unknown on error.
type Result struct {
	Behavior, Preservation bool
}

const (
	checkTest    = "TestVadaCheck"
	preserveTest = "TestVadaPreserve"
)

type gates struct {
	target     string
	experiment bool
}

func testArgs(name, target, output string) []string {
	return []string{"go", "test", "-buildvcs=false", "-mod=readonly", "-count=1", "-timeout=30s",
		output, "-run", "^" + name + "$", target}
}

func validate(item bench.Case) (gates, error) {
	spec := item.Gold.Oracle
	validRevision := regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(item.Input.Revision)
	if item.Input.Kind != "engineering" || !validRevision || spec == nil || len(spec.Check) == 0 ||
		strings.TrimSpace(spec.Failure) == "" || strings.TrimSpace(spec.Patch) == "" {
		return gates{}, errors.New("expected engineering case with pinned revision and hidden oracle")
	}
	g := gates{target: spec.Check[len(spec.Check)-1], experiment: spec.Check[0] == "env"}
	validTarget := regexp.MustCompile(`^\./[A-Za-z0-9_-]+(/[A-Za-z0-9_-]+)*$`).MatchString(g.target)
	if !validTarget {
		return gates{}, errors.New("invalid Go package target")
	}
	for name, supplied := range map[string][]string{checkTest: spec.Check, preserveTest: spec.Preserve} {
		want := testArgs(name, g.target, "-v")
		if g.experiment {
			want = append([]string{"env", "GOEXPERIMENT=jsonv2"}, want...)
		}
		if !slices.Equal(supplied, want) {
			return gates{}, errors.New("unrecognized verifier command")
		}
	}
	return g, nil
}

// Check replays the oracle on the pinned base and on a private copy with patch
// applied. It requires a trusted local Git object store, Go installation, module
// cache and bwrap. Errors omit source, subprocess output and oracle details.
func Check(ctx context.Context, item bench.Case, repo, patch string) (result Result, err error) {
	g, err := validate(item)
	if err != nil {
		return Result{}, err
	}
	if ctx.Err() != nil {
		return Result{}, fmt.Errorf("verification canceled: %w", ctx.Err())
	}
	if _, err = exec.LookPath("bwrap"); err != nil {
		return Result{}, errors.New("bwrap is required for verification")
	}
	tmp, err := os.MkdirTemp("", "verify-*")
	if err != nil {
		return Result{}, errors.New("cannot create verifier workspace")
	}
	defer func() {
		if os.RemoveAll(tmp) != nil {
			result, err = Result{}, errors.New("cannot remove verifier workspace")
		}
		if ctx.Err() != nil {
			result, err = Result{}, fmt.Errorf("verification canceled: %w", ctx.Err())
		}
	}()
	spec := item.Gold.Oracle
	base, candidate, err := prepare(ctx, tmp, repo, item.Input.Revision, g.target, spec.Patch, patch)
	if err != nil {
		return Result{}, err
	}
	box, err := sandbox(ctx, tmp, g)
	if err != nil {
		return Result{}, err
	}
	before, err := box.run(ctx, base, spec.Failure)
	if err != nil {
		return Result{}, fmt.Errorf("baseline: %w", err)
	}
	if before.Behavior || !before.Preservation {
		return Result{}, errors.New("baseline must fail behavior and pass preservation")
	}
	return box.run(ctx, candidate, "")
}

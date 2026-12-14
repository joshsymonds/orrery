//go:build proofreplay

package integration_test

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func installSelector(t *testing.T, root string) string {
	inv := readCoverageInventory(t)
	if inv.Revision != "bb66c901195661392f72f4c38a9ca35e6c798d2e" || len(inv.Blobs) != 3 {
		t.Fatal("baseline pin changed")
	}
	for file, blob := range inv.Blobs {
		if replayGit(t, ".", "rev-parse", inv.Revision+":"+file) != blob {
			t.Fatalf("wrong baseline %s", file)
		}
	}
	// Only the unmodified diff, path predicate, Go selection and scan loop.
	src := strings.Split(replayGit(t, ".", "show", inv.Revision+":scripts/check-changed.sh"), "\n")
	selector := "base=$1\n" + src[74] + "\n" + src[83] + "\n" + strings.Join(
		src[95:100],
		"\n",
	) + "\n" + strings.Join(
		src[103:185],
		"\n",
	) + "\n"
	replayWrite(t, root, "selector", selector)
	replayWrite(t, root, "legacy.sh", string(traceFile(t, replayData+"legacy.sh")))
	return filepath.Join(root, "selector")
}

func (s *ReplaySide) RunBaseline(ctx context.Context, c CutoverCase) (CutoverObservation, error) {
	o := CutoverObservation{CaseID: c.ID, Mode: "baseline", Candidate: c.Candidate, Delivery: slices.Clone(c.Delivery)}
	plans := []string{"changed"}
	switch c.Input.Variant {
	case "merge-compile":
		plans = []string{"compile ./subject"}
	case "merge-lint":
		if c.ID != "unique-lint" {
			plans = []string{"lint ./subject"}
		}
	case "fleet":
		plans = []string{"test ./... -run ^TestFleetR6_ControllerRecovery$"}
	case "android":
		plans = []string{"test ./quota"}
	}
	if c.Input.Pair {
		plans = []string{"full", "changed"}
	}
	for _, plan := range plans {
		run := c.ID + "/" + plan
		lines := plan
		if plan == "full" || plan == "changed" {
			var err error
			lines, err = s.Launch(
				ctx,
				c,
				&o,
				run,
				"selection",
				"overhead",
				"bash",
				filepath.Join(s.Cache, "legacy.sh"),
				plan,
				c.Base,
			)
			if err != nil {
				return o, err
			}
			if o.Processes[len(o.Processes)-1].ExitCode != 0 || lines == "" {
				return o, fmt.Errorf("selection failed: %s", lines)
			}
		}
		for line := range strings.Lines(lines) {
			fields := strings.Fields(line)
			var args []string
			switch fields[0] {
			case "lint":
				args = []string{"golangci-lint", "run"}
			case "compile":
				args = []string{"go", "build"}
			case "test":
				args = []string{"go", "test", "-race", "-count=1", "-v"}
				if plan == "full" {
					args = append(args, "-covermode=atomic", "-coverpkg=./...")
				}
			default:
				return o, fmt.Errorf("unexpected plan %q", line)
			}
			if _, err := s.Launch(ctx, c, &o, run, fields[0], "runner", append(args, fields[1:]...)...); err != nil {
				return o, err
			}
			addReplayVerdicts(&o, replayVerdicts(s.Journal[len(s.Journal)-1]))
		}
	}
	for _, member := range c.Obligations {
		if !slices.Contains(o.Witnesses, member) && !slices.Contains(o.Findings, member) {
			o.Uncovered = append(o.Uncovered, member)
		}
	}
	return o, nil
}

package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/interpret"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/reviewers"
	"github.com/joshsymonds/orrery/internal/store"
)

// orreryParsimony is the specialist reviewer orrery's own .orrery/project.toml declares.
const orreryParsimony = "test_parsimony"

// orreryProjectReviewers reads the reviewers of this repository's own project file through the real loader, with no
// machine pool file.
func orreryProjectReviewers(t *testing.T) []reviewers.Entry {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve the repository root: %v", err)
	}
	config := t.TempDir()
	getenv := func(name string) string {
		if name == "XDG_CONFIG_HOME" {
			return config
		}
		return ""
	}
	project, err := reviewers.Project(t.Context(), hostexec.NewLocal(), root, getenv)
	if err != nil {
		t.Fatalf("reviewers.Project(%s): %v", root, err)
	}
	return project
}

// privateReviewerLayer is the contract layer of the private ordinary agreement (internal/journeys/director/ordinary.go):
// it disables each of orrery's default reviewers, whose duties the integrated review takes on, then adds extra.
func privateReviewerLayer(extra ...reviewers.Entry) []reviewers.Entry {
	defaults := reviewers.Defaults()
	layer := make([]reviewers.Entry, 0, len(defaults)+len(extra))
	for _, d := range defaults {
		layer = append(layer, reviewers.Entry{Name: d.Name, Enabled: new(false)})
	}
	layer = append(layer, extra...)
	for i := range layer {
		layer[i].Source, layer[i].Index = "change_create", i
	}
	return layer
}

// parsimonyKept returns why roster fails to keep the project's declared reviewer, or nil when it keeps it both ways:
// as its own epic review, given the gate output runs and checking every declared must_not, and as a duty of the
// integrated release review with the same obligations and role text. The integrated review carries no gate output, so
// it cannot stand in for the separate review.
func parsimonyKept(
	ctx context.Context, roster []reviewers.Reviewer, declared reviewers.Entry, runs []store.NodeCheck,
) error {
	var errs []error
	row := store.ChangeRow{ID: "policy", Repository: "repo", Reviewers: roster}
	epic := interpret.EpicReviewers{}
	if !slices.ContainsFunc(epic.Epic(row), func(r kinds.Reviewer) bool { return r.Name == declared.Name }) {
		errs = append(errs, errors.New("no separate epic review of "+declared.Name+" is due"))
	} else if start, err := epic.Start(ctx, row, declared.Name, "base", "candidate", runs, nil); err != nil {
		errs = append(errs, fmt.Errorf("start the epic review of %s: %w", declared.Name, err))
	} else {
		var mustNot []string
		for _, a := range start.AgentGate.Assertions {
			if a.Kind == gates.KindMustNot {
				mustNot = append(mustNot, a.Text)
			}
		}
		if !slices.Equal(mustNot, declared.MustNot) {
			errs = append(errs, fmt.Errorf("the epic review checks must_not %q, the project declares %q",
				mustNot, declared.MustNot))
		}
		heading := reviewers.GateOutputSection(nil, nil)[0]
		for _, run := range runs {
			if !strings.Contains(start.Prompt, heading) || !strings.Contains(start.Prompt, run.Stdout) {
				errs = append(errs, fmt.Errorf("the epic review is not given the gate output of %s", run.ID))
			}
		}
	}
	duties := releaseDuties(roster, nil)
	i := slices.IndexFunc(duties, func(d enginehost.ReleaseDuty) bool { return d.Name == declared.Name })
	switch {
	case i < 0:
		errs = append(
			errs,
			fmt.Errorf("the integrated review carries no %s duty: %v", declared.Name, dutyNames(duties)),
		)
	case !slices.Equal(duties[i].Must, declared.Must) || !slices.Equal(duties[i].MustNot, declared.MustNot):
		errs = append(errs, fmt.Errorf("the integrated %s duty checks must %q must_not %q, the project declares %q %q",
			declared.Name, duties[i].Must, duties[i].MustNot, declared.Must, declared.MustNot))
	case declared.Prompt == nil || duties[i].Prompt != *declared.Prompt:
		errs = append(errs, fmt.Errorf("the integrated %s duty does not carry its role text", declared.Name))
	}
	return errors.Join(errs...)
}

// Orrery's own test_parsimony, as the real loader reads it from .orrery/project.toml with gate_output and its role
// file, stays due under the private ordinary agreement: its own epic review is still started with the gate output and
// every declared must_not, and the integrated release review carries it as a duty with the same obligations and role
// text. The negative controls show the same check refuses an agreement that disables it or replaces its must_nots, so
// the integrated review cannot be what silently satisfies it.
func TestIntegratedReviewKeepsOrreryTestParsimony(t *testing.T) {
	t.Parallel()
	project := orreryProjectReviewers(t)
	i := slices.IndexFunc(project, func(e reviewers.Entry) bool { return e.Name == orreryParsimony })
	if i < 0 {
		t.Fatalf("the project file declares no %s reviewer", orreryParsimony)
	}
	declared := project[i]
	if declared.GateOutput == nil || !*declared.GateOutput || len(declared.MustNot) == 0 || declared.Prompt == nil {
		t.Fatalf("the project's %s is not a gate_output reviewer with must_nots and a role file: %+v",
			orreryParsimony, declared)
	}
	runs := []store.NodeCheck{{ID: "gate-run", Argv: []string{"gate"}, Stdout: "candidate gate tail"}}
	for _, tc := range []struct {
		name string
		with []reviewers.Entry
		kept bool
	}{
		{name: "private agreement", with: privateReviewerLayer(), kept: true},
		{
			name: "agreement disables it",
			with: privateReviewerLayer(reviewers.Entry{Name: orreryParsimony, Enabled: new(false)}),
		},
		{
			name: "agreement replaces its must_nots",
			with: privateReviewerLayer(reviewers.Entry{
				Name: orreryParsimony, MustNot: []string{"The change adds no test."},
			}),
		},
	} {
		roster, err := reviewers.Merge(reviewers.Defaults(), project, tc.with)
		if err != nil {
			t.Fatalf("%s: merge: %v", tc.name, err)
		}
		err = parsimonyKept(t.Context(), roster, declared, runs)
		if tc.kept && err != nil {
			t.Errorf("%s: %v", tc.name, err)
		}
		if !tc.kept && err == nil {
			t.Errorf("%s: the check accepted a roster that drops the project's %s", tc.name, orreryParsimony)
		}
	}
}

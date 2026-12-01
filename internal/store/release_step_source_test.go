package store

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/releasestep"
)

// TestReleaseKindsGenericReplaceStepsKeepsPassedRuns checks that ReplaceReleaseSteps stores the given steps in order
// with their kind, params and source, and their then, and that the release runs of the epic are kept: a step that
// passed at a position is still passed there once the steps at that position change.
func TestReleaseKindsGenericReplaceStepsKeepsPassedRuns(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	const id = "orrery-1a2b3c4/epic-replace"
	row := fullEpic(id)
	row.ReleaseSteps = []EpicReleaseStep{
		{Step: "Old one", Target: "old target", Undo: "Old undo", Source: ReleaseSourceContract},
		{Step: "Old two", Target: "old target", Undo: "Old undo", Source: ReleaseSourceContract},
	}
	createEpic(t, s, row)
	passed := ReleaseRun{
		Part: ReleasePartStep, Position: 2, Attempt: 1, Step: "Old two", Start: "aaa111", Head: "bbb222",
		End: "ccc333", Commits: []string{"bbb222"}, Evidence: "run-2", Passed: true, At: time.Unix(1700000100, 0),
	}
	if err := s.RecordRelease(ctx, id, passed); err != nil {
		t.Fatalf("RecordRelease: %v", err)
	}

	replaced := []EpicReleaseStep{
		{
			Step: "Pin the flake", Target: "nix-config", Undo: "Pin the previous tag", Kind: releasestep.KindCommand,
			Params: releasestep.Params{Check: []string{"check-pin"}, Run: []string{"pin"}, Limit: 1800},
			Source: ReleaseSourceProject,
		},
		{Step: "Changed two", Target: "new target", Undo: "New undo", Source: ReleaseSourceContract},
		{
			Step:   "Install on the phone",
			Target: "the phone",
			Undo:   "Install the previous build",
			Source: ReleaseSourceProject,
		},
	}
	if err := s.ReplaceReleaseSteps(ctx, id, replaced, "New then"); err != nil {
		t.Fatalf("ReplaceReleaseSteps: %v", err)
	}

	got, err := s.Epic(ctx, id)
	if err != nil {
		t.Fatalf("Epic: %v", err)
	}
	if !reflect.DeepEqual(got.ReleaseSteps, replaced) {
		t.Errorf("release steps = %+v, want %+v", got.ReleaseSteps, replaced)
	}
	if got.ReleaseThen != "New then" {
		t.Errorf("release then = %q, want %q", got.ReleaseThen, "New then")
	}

	flow, err := s.EpicFlow(ctx, id)
	if err != nil {
		t.Fatalf("EpicFlow: %v", err)
	}
	if !reflect.DeepEqual(flow.Releases, []ReleaseRun{passed}) {
		t.Errorf("release runs = %+v, want the one passed run %+v", flow.Releases, passed)
	}
	proofs := ReleaseProofs(flow)
	states := make([]string, 0, len(proofs))
	for _, proof := range proofs {
		states = append(states, proof.State)
	}
	if want := []string{ReleaseWaiting, ReleasePassed, ReleaseWaiting}; !reflect.DeepEqual(states, want) {
		t.Errorf("proof states = %v, want %v: the run passed at position 2 and stays there", states, want)
	}
}

// TestReleaseKindsGenericSourceEmptyBeforeChange checks that a release step inserted with no source reads back with the
// empty source, which is what a step stored before sources were kept reads as.
func TestReleaseKindsGenericSourceEmptyBeforeChange(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	const id = "orrery-1a2b3c4/epic-no-source"
	row := fullEpic(id)
	row.ReleaseSteps = []EpicReleaseStep{
		{Step: "Install on the phone", Target: "the phone", Undo: "Install the previous build"},
	}
	createEpic(t, s, row)

	got, err := s.Epic(ctx, id)
	if err != nil {
		t.Fatalf("Epic: %v", err)
	}
	if len(got.ReleaseSteps) != 1 || got.ReleaseSteps[0].Source != "" {
		t.Errorf("release steps = %+v, want one step with an empty source", got.ReleaseSteps)
	}
}

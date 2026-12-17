package store

import (
	"context"
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/releasestep"
)

// TestReleaseStepKindAndParamsReadBack checks that a release step's kind and the parameters of that kind are stored
// with the step and read back as they were given, beside a step with no kind, which reads back with none.
func TestReleaseStepKindAndParamsReadBack(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	const id = "orrery-1a2b3c4/epic-kinds"
	row := fullEpic(id)
	row.ReleaseSteps = []EpicReleaseStep{
		{
			Step: "Pin the flake", Target: "nix-config", Undo: "Pin the previous tag", Kind: releasestep.KindCommand,
			Params: releasestep.Params{
				Check: []string{"check-pin", "{candidate}"}, Run: []string{"pin", "{candidate}"}, Limit: 1800,
			},
		},
		{
			Step: "Update", Target: "vermissian", Undo: "Update to the previous pin", Kind: releasestep.KindCommand,
			Params: releasestep.Params{
				Check: []string{"check-update"}, Run: []string{"update"}, On: releasestep.OnControllerValue,
				Limit: 7200,
			},
		},
		{Step: "Install on the phone", Target: "the phone", Undo: "Install the previous build"},
	}
	createEpic(t, s, row)

	got, err := s.Epic(ctx, id)
	if err != nil {
		t.Fatalf("Epic: %v", err)
	}
	if !reflect.DeepEqual(got.ReleaseSteps, row.ReleaseSteps) {
		t.Errorf("release steps = %+v, want %+v", got.ReleaseSteps, row.ReleaseSteps)
	}
}

// TestReleaseProofRunsWhileTheCheckOfAKindStepRuns checks that a release step that names a kind is running while the
// check stored under its work id runs, and waiting once that check has ended with no release run recorded for it, the
// same way an agent step's proof follows its step.
func TestReleaseProofRunsWhileTheCheckOfAKindStepRuns(t *testing.T) {
	t.Parallel()
	node := NodeRun{Path: "release", ID: "id-release", Kind: releaseKind, State: NodeRunning, Attempt: 1}
	id := ReleaseStepWorkID(node, nil, 1)
	flow := EpicFlow{
		Epic: ChangeRow{ReleaseSteps: []EpicReleaseStep{{
			Step: "push main", Target: "origin", Undo: "revert", Kind: releasestep.KindPushMain,
			Params: releasestep.Params{Branch: "main"},
		}}},
		Runs:   []NodeRun{node},
		Checks: []NodeCheck{{ID: id, State: NodeRunning}},
	}
	if got := ReleaseProofs(flow); len(got) != 1 || got[0].State != ReleaseRunning {
		t.Errorf("ReleaseProofs with the step's check running = %+v, want the step running", got)
	}
	flow.Checks[0].State = NodeEnded
	if got := ReleaseProofs(flow); len(got) != 1 || got[0].State != ReleaseWaiting {
		t.Errorf("ReleaseProofs with the step's check ended = %+v, want the step waiting", got)
	}
}

// TestReleaseKindsGenericLegacyParamsDecode checks that a step stored before the engine stopped carrying out the pin,
// update and hosts kinds still reads back: the parameters of those kinds that releasestep.Params no longer holds are
// dropped, and the parameters it still holds read back as they were stored.
func TestReleaseKindsGenericLegacyParamsDecode(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	const id = "orrery-1a2b3c4/epic-legacy"
	row := fullEpic(id)
	row.ReleaseSteps = []EpicReleaseStep{{
		Step: "Update", Target: "vermissian", Undo: "Update to the previous pin", Kind: "update",
		Params: releasestep.Params{Run: []string{"update"}},
	}}
	createEpic(t, s, row)
	const legacy = `{"branch":"main","flake":"~/nix-config","units":["orreryd"],"nix":["flake.nix"],"run":["update"]}`
	if _, err := s.fixtureExec(ctx,
		`UPDATE epic_release_steps SET params = $1 WHERE epic = $2 AND position = 1`, legacy, id,
	); err != nil {
		t.Fatalf("store the legacy params: %v", err)
	}

	got, err := s.Epic(ctx, id)
	if err != nil {
		t.Fatalf("Epic: %v", err)
	}
	want := releasestep.Params{Branch: "main", Run: []string{"update"}}
	if len(got.ReleaseSteps) != 1 || !reflect.DeepEqual(got.ReleaseSteps[0].Params, want) {
		t.Errorf("release steps = %+v, want one step with params %+v", got.ReleaseSteps, want)
	}
}

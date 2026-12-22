package proof

import "testing"

func baselineKey(t *testing.T, edit func(*ActivationSpec)) StageKey {
	t.Helper()
	spec := ActivationSpec{
		Actor: "director", Authority: "reviewed", Change: "c", Candidate: "base", ExecutionBase: "base",
		Task: "T1", TaskVersion: 1, Try: 1, Slot: new(uint32), TaskStage: taskBaseline, Requirement: "R1",
		EvidenceRun: "run", EvidenceDigest: "item", InputDigest: "r1", ResolutionDigest: "resolved",
		Snapshot: "snapshot", PolicyDigest: "policy", DeclarationDigest: "declaration",
	}
	if edit != nil {
		edit(&spec)
	}
	activation, err := FreezeActivation(spec)
	if err != nil {
		t.Fatal(err)
	}
	return StageKey{Activation: activation, Stage: taskBaseline}
}

func TestSharesBaseline(t *testing.T) {
	t.Parallel()
	key := baselineKey(t, nil)
	linked := func(edit func(*ActivationSpec)) StageKey {
		return baselineKey(t, func(s *ActivationSpec) {
			s.Requirement, s.InputDigest = "R2", "r2"
			if edit != nil {
				edit(s)
			}
		})
	}
	if other := linked(nil); !key.SharesBaseline(other) || !other.SharesBaseline(key) {
		t.Fatal("two Requirements of one Task run should share its baseline")
	}
	if key.SharesBaseline(key) {
		t.Error("a baseline cannot borrow from itself")
	}
	for name, edit := range map[string]func(*ActivationSpec){
		"actor":          func(s *ActivationSpec) { s.Actor = "other" },
		"base":           func(s *ActivationSpec) { s.Candidate = "moved" },
		"task":           func(s *ActivationSpec) { s.Task = "T2" },
		"version":        func(s *ActivationSpec) { s.TaskVersion++ },
		"try":            func(s *ActivationSpec) { s.Try++ },
		"slot":           func(s *ActivationSpec) { *s.Slot = 1 },
		"rerun":          func(s *ActivationSpec) { s.Attempt++ },
		"run":            func(s *ActivationSpec) { s.EvidenceRun = "another run" },
		"evidence":       func(s *ActivationSpec) { s.EvidenceDigest = "another item" },
		"policy":         func(s *ActivationSpec) { s.PolicyDigest = "another policy" },
		"snapshot":       func(s *ActivationSpec) { s.Snapshot = "another delivery" },
		"stage":          func(s *ActivationSpec) { s.TaskStage = "task-candidate" },
		"no requirement": func(s *ActivationSpec) { s.Requirement = "" },
	} {
		if key.SharesBaseline(linked(edit)) {
			t.Errorf("shared a baseline with a different %s", name)
		}
	}
	other := linked(nil)
	other.Gate = "check"
	if key.SharesBaseline(other) {
		t.Error("shared a baseline across gates")
	}
	candidate, green := key, linked(nil)
	candidate.Stage, green.Stage = "task-candidate", "task-candidate"
	if candidate.SharesBaseline(green) {
		t.Error("only a baseline can be shared")
	}
}

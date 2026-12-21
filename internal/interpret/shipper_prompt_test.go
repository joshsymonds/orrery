package interpret

import (
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestShipperPromptScope(t *testing.T) {
	t.Parallel()
	w := twoReleaseWorld(t)
	queue := []store.ShippingEntry{
		{
			ID:         runEpic,
			Phase:      store.PhaseReleasing,
			Path:       "release",
			Repository: w.repo,
			Steps:      []store.EpicReleaseStep{pushMainStep()},
			Last:       store.Shipping{Reason: "incompatible migration\nRAW LOG PAYLOAD"},
		},
		{
			ID:         releaseSecondEpic,
			Phase:      store.PhaseReleasing,
			Path:       "release",
			Repository: w.repo,
			Steps:      []store.EpicReleaseStep{pushMainStep()},
		},
		{
			ID:         "solo",
			Phase:      store.PhaseReleasing,
			Path:       "release",
			Repository: w.repo,
			Steps:      []store.EpicReleaseStep{tagStep()},
		},
		{ID: "later", Phase: "building", Repository: w.repo},
	}
	err := w.runner.startShipper(
		t.Context(),
		w.flowOf(runEpic).Epic,
		Action{Path: releaseNodePath},
		runClock(),
		queue,
		"",
		store.Shipping{ID: "prompt-example"},
		"",
	)
	if err != nil {
		t.Fatal(err)
	}
	checkShipperPrompt(t, w.fakes.steps.calls[0])
}

func checkShipperPrompt(t *testing.T, call enginehost.StepStart) {
	t.Helper()
	if !strings.HasPrefix(call.Prompt, "Choose what to ship") || strings.Contains(call.Prompt, "RAW LOG PAYLOAD") ||
		strings.Contains(call.Prompt, "when/why to release?") {
		t.Errorf("unexpected framing or raw step output: %s", call.Prompt)
	}
	for _, word := range []string{
		"omit reconsider", "ready=true", "ready=false", "incompatible migration", "Interfaces", "11 December 2026",
		"effects=" + runEpic, "effects=solo",
	} {
		if !strings.Contains(call.Prompt, word) {
			t.Errorf("missing %q", word)
		}
	}
	if strings.Count(call.Prompt, "effects="+runEpic) != 2 {
		t.Fatal("compatible publishers are not marked together")
	}
	if call.ReturnCheck == nil {
		t.Fatal("missing return check")
	}
	raw := `{"status":"done","members":["` + runEpic + `","` + releaseSecondEpic + `"],"reason":"shared push"}`
	if failures := call.ReturnCheck(t.Context(), []byte(raw)); len(failures) > 0 {
		t.Fatalf("compatible group refused: %v", failures)
	}
}

func TestShipperPromptActiveInstructionOnPipeline(t *testing.T) {
	t.Parallel()
	w := newKindWorld(t, nil, pushMainStep())
	const other = "orrery-1a2b3c4/pipeline"
	w.createEpic(other, "building", tagStep())
	execStoreFile(t, w.path, "UPDATE epics SET paused=1 WHERE id=$1", other)
	if err := w.s.SetShippingInstruction(
		t.Context(),
		other,
		"keep releases together",
		time.Time{},
		store.Maker{By: store.MakerOwner},
		runClock(),
	); err != nil {
		t.Fatal(err)
	}
	w.pass()
	if len(w.fakes.steps.calls) != 1 || !strings.Contains(w.fakes.steps.calls[0].Prompt, "keep releases together") ||
		len(w.fakes.checks.calls) > 0 {
		t.Fatal("ignored owner direction on approaching work")
	}
}

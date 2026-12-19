package suite

import (
	"slices"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
)

func TestCommissionCLI(t *testing.T) {
	t.Parallel()
	cases, err := selectCases("case-commission-cli", true)
	if err != nil || len(cases) != 1 {
		t.Fatalf("commission-cli: %v", err)
	}
	sc := cases[0]
	for _, name := range []string{"signed-tag", "pin", "controller-active", "workers-active", "publication-restart", "gate-reports", "specialist-gate-output", "go-test-invocations", "task-evidence", "assessment-reads"} {
		if !slices.Contains(sc.Required, name) {
			t.Errorf("missing %s", name)
		}
	}
}

func TestCommissionQuery(t *testing.T) {
	t.Parallel()
	cases, err := selectCases("case-commission-query", true)
	if err != nil || len(cases) != 1 {
		t.Fatalf("commission-query: %v", err)
	}
	for _, name := range []string{"query-work", "query-overlap", "query-correction", "publication", "go-test-invocations"} {
		if !slices.Contains(cases[0].Required, name) {
			t.Errorf("missing %s", name)
		}
	}
}

func TestCommissionQueryWork(t *testing.T) {
	t.Parallel()
	const scan = `[{"Plan":{"Actual Rows":1,"Shared Read Blocks":7,"Plans":[{"Actual Rows":128}]}}]`
	const seek = `[{"Plan":{"Actual Rows":1,"Shared Hit Blocks":3,"Plans":[{"Actual Rows":1,"Index Name":"history_pkey"}]}}]`
	phases := []string{"base", "first", "fixed"}
	events := make([]journeys.Event, 0, len(phases))
	for i, phase := range phases {
		events = append(
			events,
			journeys.Event{
				Source:  "postgres",
				Name:    "query-plan",
				Role:    "implementer",
				Attempt: "writer",
				Phase:   phase,
				Data:    []byte([]string{scan, scan, seek}[i]),
			},
		)
	}
	if !queryCorrection(events) {
		t.Fatal("lost indexed correction")
	}
	for _, bad := range []string{scan, strings.Replace(seek, "history_pkey", "other", 1), strings.Replace(seek, "Blocks\":3", "Blocks\":7", 1), "[]"} {
		events[2].Data = []byte(bad)
		if queryCorrection(events) {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestCommissionRequiresPublicationRecovery(t *testing.T) {
	t.Parallel()
	events := []journeys.Event{
		wakeFact("pin-pushed", wakeCandidate),
		{Source: "fixture", Kind: journeys.Process, Name: "daemon", Phase: "exit", Outcome: "killed"},
		{Source: "fixture", Kind: journeys.Process, Name: "daemon", Phase: "ready"},
		wakeFact("publication-restart", wakeCandidate),
		wakeFact("controller-active", wakeCandidate), wakeFact("workers-active", wakeCandidate),
	}
	if !recoveredPin(events, wakeCandidate) {
		t.Fatal("missing recovery")
	}
	for i := range events {
		if recoveredPin(slices.Delete(slices.Clone(events), i, i+1), wakeCandidate) {
			t.Errorf("accepted missing event %d", i)
		}
	}
}

func TestCommissionSameCandidateDifferentStage(t *testing.T) {
	t.Parallel()
	facts := inspectionFacts{Candidate: wakeCandidate, Stage: "release"}
	c := &v1.ProofRecord_Consumer{
		Scope:      &v1.ProofRecord_Scope{Candidate: wakeCandidate},
		ConsumerId: "release/accepted-claim",
	}
	e := &v1.ProofsGetResponse_Entry{Consumer: c}
	if !inspectionPinnedReceiver(e, facts) {
		t.Fatal("lost the release receiver")
	}
	c.ConsumerId = "integrate/accepted-claim"
	if inspectionPinnedReceiver(e, facts) {
		t.Fatal("integration proof cannot stand in for release")
	}
}

func TestCommissionPinMustSettleBeforeRecheck(t *testing.T) {
	t.Parallel()
	const (
		prefix  = "pin check rev\npin run rev\n"
		settled = "pin settled rev\n"
		recheck = "pin check rev\n"
		suffix  = "controller check rev\ncontroller run rev\ncontroller check rev\nworkers check rev\nworkers run rev\nworkers check rev\n"
	)
	for _, middle := range []string{settled + recheck, recheck, recheck + settled, settled + settled + recheck} {
		if deploymentOrder([]byte(prefix+middle+suffix), "rev") != (middle == settled+recheck) {
			t.Errorf("wrong result for %q", middle)
		}
	}
}

func TestCommissionWriterNeedsOwnFailedCapture(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"greeting", "farewell"} {
		overlay := "-overlay=" + name + "-overlay.json"
		prompt := strings.Replace(briefAt(briefBase, "1", failingGreeting), "go test ", "go test "+overlay+" ", 1)
		if name == "farewell" {
			prompt = strings.ReplaceAll(prompt, "TestGreeting", "TestFarewell")
		}
		if !overlapBaseline(prompt, briefBase, name) {
			t.Fatal("lost valid " + name + " receipt")
		}
		for _, bad := range []string{
			overlay + "\n" + strings.Replace(prompt, overlay+" ", "", 1),
			strings.Replace(prompt, "--- FAIL:", "build failed\n```\n--- FAIL:", 1),
			strings.Replace(prompt, briefBase, briefOther, 1),
		} {
			if overlapBaseline(bad, briefBase, name) {
				t.Errorf("credited wrong %s baseline: %s", name, bad)
			}
		}
	}
}

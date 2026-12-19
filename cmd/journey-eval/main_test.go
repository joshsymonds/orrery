package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/observe"
	"github.com/joshsymonds/orrery/internal/journeys/timeline"
)

const revision = "baa6912ba3648ce0de291459aaee3a9ae4b0a228"

// A failed command followed by another turn in the original process. The
// independent assertion checks that the failure was handled as expected.
func handoff(t *testing.T) timeline.Evidence {
	t.Helper()
	log := observe.New()
	emit := func(kind journeys.Kind, name, phase, cause, outcome string, n int) string {
		return log.Emit(journeys.Event{
			Source: "peer", Attempt: "process-1", Role: "director", Kind: kind, Name: name,
			Phase: phase, Cause: cause, Outcome: outcome, Bytes: n,
		}).ID
	}
	emit(journeys.Process, "model", "start", "", "", 0)
	first := emit(journeys.Prompt, "turn", "start", "", "", 48)
	cmd := emit(journeys.Command, "env", "start", "", "", 0)
	emit(journeys.Command, "env", "end", cmd, "failed", 194)
	emit(journeys.Prompt, "turn", "end", first, "ok", 0)
	second := emit(journeys.Prompt, "turn", "start", "", "", 599)
	emit(journeys.Prompt, "turn", "end", second, "ok", 0)
	log.Emit(journeys.Event{Source: "peer", Attempt: "process-2", Role: "planner",
		Kind: journeys.Process, Name: "model", Phase: "start"})
	log.Emit(journeys.Event{Source: "observer", Kind: journeys.Proof, Name: "merge-blocked", Outcome: "ok"})
	log.Emit(journeys.Event{Source: "go-tests", Kind: journeys.Command, Name: "merge-gate"})
	log.Emit(journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: "begin", Outcome: "accepted"})
	sc := journeys.Scenario{Name: "handoff", Required: []string{"blocked"}}
	ev, err := timeline.Report(sc, revision, journeys.Result{
		Version: 1, Name: sc.Name, Revision: revision, Passed: true,
		Checks: []journeys.Check{{Name: "blocked", Pass: true}}, Events: log.Snapshot(),
	}, nil, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return ev
}

func save(t *testing.T, ev timeline.Evidence) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "handoff.json")
	b, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestOfflineWork(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	if !run([]string{revision, save(t, handoff(t))}, &out) {
		t.Fatalf("failed to evaluate handoff: %s", &out)
	}
	var got struct {
		Scenario, Revision, Verdict, Failure string
		Checks                               map[string]bool
		Ambiguity                            []string
		ElapsedNs                            int64
		Roles                                map[string]map[string]int
		Total, GoTests, Proof                map[string]int
		OwnerAcceptances                     int
		Provider                             map[string]any
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Scenario != "handoff" || got.Revision != revision || got.Verdict != "pass" || got.Failure != "" ||
		!got.Checks["blocked"] || len(got.Ambiguity) != 0 || got.ElapsedNs != 1e9 {
		t.Errorf("incorrect verdict or provenance: %s", &out)
	}
	d := got.Roles["director"]
	if d["starts"] != 1 || d["prompts"] != 2 || d["promptBytes"] != 647 || d["commands"] != 1 ||
		d["failedCommands"] != 1 || d["commandBytes"] != 194 || got.Roles["planner"]["starts"] != 1 ||
		got.Total["starts"] != 2 || got.Total["commands"] != 1 || got.GoTests["merge-gate"] != 1 ||
		got.Proof["merge-blocked"] != 1 || got.OwnerAcceptances != 1 {
		t.Errorf("work was lost or double counted: %s", &out)
	}
	if got.Provider["source"] != "offline" {
		t.Fatalf("missing offline attribution: %s", &out)
	}
	for _, key := range []string{"billedTokens", "cacheReadTokens", "cacheWriteTokens", "spend"} {
		if v, ok := got.Provider[key]; !ok || v != nil {
			t.Errorf("want explicit unknown for %s: %s", key, &out)
		}
	}
}

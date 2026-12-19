package suite

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/runinfo"
)

// gateCapture keeps every event exactly as it is emitted, with no clock or identity of its own, so a test sees any
// time or identity the emitter sets. gateFactsIn calls only Emit.
type gateCapture struct {
	journeys.Recorder
	events []journeys.Event
}

func (c *gateCapture) Emit(e journeys.Event) journeys.Event {
	c.events = append(c.events, e)
	return e
}

// gateSecret is a value a real launch inherits that must never leave the world.
const gateSecret = "JOURNEY_SECRET=attempt-9f2e"

// gateObservedTraces writes, under names in order, one delivery's traces into a new directory: two named executions,
// the check gate, an unexpected scripts/proof action, a discovery and a publication that is not a gate or proof.
func gateObservedTraces(t *testing.T, names [6]string) string {
	t.Helper()
	runInfo := runinfo.Env + "=/work/home/.local/state/orrery/gates/holders/evidence-c1/run-info"
	run, holder := []string{"scripts/proof", "run", "greeting"}, gateHolderArgv("437", "scripts/command-env")
	traces := [6][]byte{
		gateTraceOf(run, holder, []string{runInfo, gateReviewedEnv, gateSecret}),
		gateTraceOf([]string{"scripts/check"}, gateHolderArgv("437", "scripts/check"), []string{runInfo, gateSecret}),
		gateTraceOf([]string{"scripts/proof", "list", "greeting"}, nil, []string{gateReviewedEnv}),
		gateTraceOf([]string{"scripts/proof", "discover", "greeting"}, nil, []string{gateReviewedEnv, gateSecret}),
		gateTraceOf([]string{"scripts/publish", "run", "c1"}, nil, []string{gateSecret}),
		gateTraceOf(run, holder, []string{runInfo, gateReviewedEnv}),
	}
	dir := t.TempDir()
	for i, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), traces[i], 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// gateObservation is the one public event an actual launch named name may leave.
func gateObservation(name string) journeys.Event {
	return journeys.Event{Source: "gate-observer", Kind: journeys.Proof, Name: name, Phase: "observed"}
}

// Every traced launch is counted once by its fixed name, in the same order however its traces are listed, after the
// unchanged private facts. Nothing a launch carried reaches the report.
func TestGateFactsObservesEachLaunch(t *testing.T) {
	t.Parallel()
	want := []journeys.Event{
		gateObservation("package-gate"),
		gateObservation("recipe-discovery"),
		gateObservation("recipe-run"),
		gateObservation("recipe-run"),
		gateObservation("unknown-proof-command"),
	}
	for _, names := range [][6]string{
		{"a", "b", "c", "d", "e", "f"},
		{"f", "e", "d", "c", "b", "a"},
		{"c", "f", "a", "e", "b", "d"},
	} {
		dir := gateObservedTraces(t, names)
		rec := &gateCapture{}
		if err := gateFactsIn(context.Background(), dir, rec); err != nil {
			t.Fatalf("traces %v: %v", names, err)
		}
		launches, err := gateLaunches(dir)
		if err != nil {
			t.Fatal(err)
		}
		private, err := json.Marshal(launches)
		if err != nil {
			t.Fatal(err)
		}
		if len(rec.events) == 0 {
			t.Fatalf("traces %v: nothing recorded", names)
		}
		facts := rec.events[0]
		if facts.Source != "observer" || facts.Kind != journeys.Command || facts.Name != gateFactsEvent ||
			facts.Phase != "end" || facts.Outcome != "ok" || !bytes.Equal(facts.Data, private) {
			t.Errorf("traces %v: private facts %+v (%s), want %s", names, facts, facts.Data, private)
		}
		if got := rec.events[1:]; !reflect.DeepEqual(got, want) {
			t.Errorf("traces %v: observations %+v, want %+v", names, got, want)
		}
		report, err := json.Marshal(rec.events)
		if err != nil {
			t.Fatal(err)
		}
		for _, leak := range []string{"9f2e", "greeting", "scripts/", "/work/", "evidence-c1", "list"} {
			if strings.Contains(string(report), leak) {
				t.Errorf("traces %v: report %s keeps %q", names, report, leak)
			}
		}
	}
}

// A read that fails, or a delivery cancelled before its facts are recorded, leaves only the private failure: no
// launch is counted from facts the checks refuse. No launch counts nothing.
func TestGateFactsObservesNothingUnread(t *testing.T) {
	t.Parallel()
	names := [6]string{"a", "b", "c", "d", "e", "f"}
	malformed := gateObservedTraces(t, names)
	if err := os.WriteFile(filepath.Join(malformed, "g"), []byte("argv=scripts/check\x00"), 0o600); err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	cases := []struct {
		name string
		ctx  context.Context
		dir  string
	}{
		{"absent traces", context.Background(), filepath.Join(t.TempDir(), "absent")},
		{"malformed trace", context.Background(), malformed},
		{"cancelled", cancelled, gateObservedTraces(t, names)},
	}
	for _, c := range cases {
		rec := &gateCapture{}
		if err := gateFactsIn(c.ctx, c.dir, rec); err == nil {
			t.Errorf("%s: gateFactsIn succeeded", c.name)
		}
		failed := gateObserved(gateFactsEvent)
		if !reflect.DeepEqual(rec.events, []journeys.Event{failed}) {
			t.Errorf("%s: recorded %+v, want only %+v", c.name, rec.events, failed)
		}
	}
	rec := &gateCapture{}
	if err := gateFactsIn(context.Background(), t.TempDir(), rec); err != nil || len(rec.events) != 1 ||
		rec.events[0].Outcome != "ok" {
		t.Errorf("no traces: recorded %+v, %v; want only ok facts", rec.events, err)
	}
}

// The observations add nothing to the gate verdicts, which read only the observer's facts, and are not participant
// work in a delivery budget.
func TestGateObservationsLeaveOtherChecks(t *testing.T) {
	t.Parallel()
	rec := &gateCapture{}
	dir := gateObservedTraces(t, [6]string{"a", "b", "c", "d", "e", "f"})
	if err := gateFactsIn(context.Background(), dir, rec); err != nil {
		t.Fatal(err)
	}
	observations := rec.events[1:]
	if len(observations) == 0 {
		t.Fatal("no observations")
	}
	ordinary := gateFactEvents(t, gateEdit{})
	observed := slices.Concat(ordinary, observations)
	for name, verdict := range map[string]func([]journeys.Event) []journeys.Check{
		"gateChecks": gateChecks, "ordinaryGateChecks": ordinaryGateChecks,
	} {
		if got, want := verdict(observed), verdict(ordinary); !reflect.DeepEqual(got, want) {
			t.Errorf("%s with observations %+v, without %+v", name, got, want)
		}
	}
	if !withinDeliveryBudget(observations, map[string]int{}) {
		t.Error("observations counted as delivery work")
	}
}

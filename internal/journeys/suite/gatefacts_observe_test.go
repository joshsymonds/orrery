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

	"google.golang.org/protobuf/encoding/protojson"

	enginepb "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/fixture"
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

func TestGateMetricsBindBothCommands(t *testing.T) {
	t.Parallel()
	const repo = "/work/project"
	capture := []string{"/usr/bin/env", "go", "test", "-count=1", "-v", "-run", "^TestGreeting$", "."}
	for name, edit := range map[string]func(*enginepb.CommandMetricsResponse){
		"complete":       nil,
		"wrong project":  func(r *enginepb.CommandMetricsResponse) { r.Project = "another" },
		"wrong command":  func(r *enginepb.CommandMetricsResponse) { r.Argv = []string{"scripts/check"} },
		"omitted run":    func(r *enginepb.CommandMetricsResponse) { r.Page.Omitted, r.Page.Total = 1, 4 },
		"repeated grant": func(r *enginepb.CommandMetricsResponse) { r.Runs[1].Grant = r.Runs[0].Grant },
	} {
		var replies, requests bytes.Buffer
		write := json.NewEncoder(&replies)
		commands := [][]string{{"scripts/check"}, capture}
		for i, argv := range commands {
			res := &enginepb.CommandMetricsResponse{Project: repo, Argv: argv, Page: &enginepb.SignalPageResult{}}
			if i == 1 {
				for _, grant := range []string{"red", "witness", "green"} {
					res.Runs = append(res.Runs, &enginepb.CommandRun{Kind: "node check", Grant: grant})
				}
				res.Page.Total = 3
				if edit != nil {
					edit(res)
				}
			}
			out, err := protojson.Marshal(res)
			if err != nil || write.Encode(effect{Output: out}) != nil {
				t.Fatal("encode metrics response", err)
			}
		}
		rec := &gateCapture{}
		d := delivery{rt: &runtime{World: &fixture.World{Repo: repo}}}
		err := d.checkMetrics(&turn{rec: rec, send: json.NewEncoder(&requests), read: json.NewDecoder(&replies)})
		if edit != nil {
			if err == nil {
				t.Errorf("accepted %s", name)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		read := json.NewDecoder(&requests)
		for _, argv := range commands {
			var a action
			var q enginepb.CommandMetricsRequest
			if read.Decode(&a) != nil || !slices.Equal(a.Argv, []string{"/bin/orrery", "tool", "command_metrics"}) ||
				protojson.Unmarshal(a.Input, &q) != nil || q.GetProject() != repo || !slices.Equal(q.GetArgv(), argv) {
				t.Errorf("missing exact metrics read for %q", argv)
			}
		}
		var captures []gateSize
		if !gateRead(rec.events, captureGrantsEvent, &captures) || len(captures) != 3 {
			t.Error("missing capture admission evidence")
		}
	}
}

// gateSecret is a value a real launch inherits that must never leave the world.
const gateSecret = "JOURNEY_SECRET=attempt-9f2e"

// gateObservedTraces writes, under names in order, one delivery's traces into a new directory: two named executions,
// the check gate, an unexpected scripts/proof action, a discovery, a publication that is not a gate or proof and the
// changed-package check gate.
func gateObservedTraces(t *testing.T, names [7]string) string {
	t.Helper()
	runInfo := runinfo.Env + "=/work/home/.local/state/orrery/gates/holders/evidence-c1/run-info"
	run, holder := []string{"scripts/proof", "run", "greeting"}, gateHolderArgv("437", "scripts/command-env")
	traces := [7][]byte{
		gateTraceOf(run, holder, []string{runInfo, gateReviewedEnv, gateSecret}),
		gateTraceOf([]string{"scripts/check"}, gateHolderArgv("437", "scripts/check"), []string{runInfo, gateSecret}),
		gateTraceOf([]string{"scripts/proof", "list", "greeting"}, nil, []string{gateReviewedEnv}),
		gateTraceOf([]string{"scripts/proof", "discover", "greeting"}, nil, []string{gateReviewedEnv, gateSecret}),
		gateTraceOf([]string{"scripts/publish", "run", "c1"}, nil, []string{gateSecret}),
		gateTraceOf(run, holder, []string{runInfo, gateReviewedEnv}),
		gateTraceOf([]string{"scripts/check", "changed"}, gateHolderArgv("437", "scripts/check"),
			[]string{runInfo, gateSecret}),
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

// gateStatus is the public end of one observation: ok after every launch it counted, or failed with none.
func gateStatus(outcome string) journeys.Event {
	return journeys.Event{Source: "gate-observer", Kind: journeys.Proof, Name: "gate-observation", Phase: "end",
		Outcome: outcome}
}

// Every traced launch is counted once by its fixed name, in the same order however its traces are listed, after the
// unchanged private facts and before the ok status. Nothing a launch carried reaches the report.
func TestGateFactsObservesEachLaunch(t *testing.T) {
	t.Parallel()
	want := []journeys.Event{
		gateObservation("changed-package-gate"),
		gateObservation("package-gate"),
		gateObservation("recipe-discovery"),
		gateObservation("recipe-run"),
		gateObservation("recipe-run"),
		gateObservation("unknown-proof-command"),
		gateStatus("ok"),
	}
	for _, names := range [][7]string{
		{"a", "b", "c", "d", "e", "f", "g"},
		{"g", "f", "e", "d", "c", "b", "a"},
		{"c", "g", "f", "a", "e", "b", "d"},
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

// A read that fails, or a delivery cancelled before its facts are recorded, leaves the private failure and a failed
// public status: no launch is counted from facts the checks refuse. No launch is a known zero, closed by an ok status.
func TestGateFactsObservesNothingUnread(t *testing.T) {
	t.Parallel()
	names := [7]string{"a", "b", "c", "d", "e", "f", "g"}
	malformed := gateObservedTraces(t, names)
	if err := os.WriteFile(filepath.Join(malformed, "h"), []byte("argv=scripts/check\x00"), 0o600); err != nil {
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
		want := []journeys.Event{gateObserved(gateFactsEvent), gateStatus("failed")}
		if !reflect.DeepEqual(rec.events, want) {
			t.Errorf("%s: recorded %+v, want only %+v", c.name, rec.events, want)
		}
	}
	rec := &gateCapture{}
	if err := gateFactsIn(context.Background(), t.TempDir(), rec); err != nil || len(rec.events) != 2 ||
		rec.events[0].Outcome != "ok" || !reflect.DeepEqual(rec.events[1], gateStatus("ok")) {
		t.Errorf("no traces: recorded %+v, %v; want only ok facts and status", rec.events, err)
	}
}

// The observations add nothing to the gate verdicts, which read only the observer's facts, and are not participant
// work in a delivery budget.
func TestGateObservationsLeaveOtherChecks(t *testing.T) {
	t.Parallel()
	rec := &gateCapture{}
	dir := gateObservedTraces(t, [7]string{"a", "b", "c", "d", "e", "f", "g"})
	if err := gateFactsIn(context.Background(), dir, rec); err != nil {
		t.Fatal(err)
	}
	observations := rec.events[1:]
	if len(observations) == 0 {
		t.Fatal("no observations")
	}
	ordinary := gateFactEvents(t, gateEdit{})
	observed := slices.Concat(ordinary, observations)
	if got, want := gateChecks(observed), gateChecks(ordinary); !reflect.DeepEqual(got, want) {
		t.Errorf("gate checks with observations %+v, without %+v", got, want)
	}
	if !withinDeliveryBudget(observations, map[string]int{}) {
		t.Error("observations counted as delivery work")
	}
}

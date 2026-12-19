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

func TestReportIdentityAndVerdict(t *testing.T) {
	t.Parallel()
	for name, edit := range map[string]func(*timeline.Evidence){
		"schema":               func(r *timeline.Evidence) { r.Version++ },
		"scenario":             func(r *timeline.Evidence) { r.Name = "another" },
		"wrong revision":       func(r *timeline.Evidence) { r.Revision = "0123456789abcdef0123456789abcdef01234567" },
		"dirty for clean":      func(r *timeline.Evidence) { r.Revision += "-dirty" },
		"missing checks":       func(r *timeline.Evidence) { r.Checks = nil },
		"duplicate check":      func(r *timeline.Evidence) { r.Checks = append(r.Checks, r.Checks[0]) },
		"failed check":         func(r *timeline.Evidence) { r.Checks[0].Pass = false },
		"failed stage":         func(r *timeline.Evidence) { r.Failure = "lost child" },
		"silent failure":       func(r *timeline.Evidence) { r.Passed = false },
		"no events":            func(r *timeline.Evidence) { r.Events = nil },
		"missing elapsed":      func(r *timeline.Evidence) { r.Elapsed = 0 },
		"conflicting timeline": func(r *timeline.Evidence) { r.Time.PromptBytes++ },
	} {
		r := handoff(t)
		edit(&r)
		var out bytes.Buffer
		ok := run([]string{revision, save(t, r)}, &out)
		var s summary
		if err := json.Unmarshal(out.Bytes(), &s); err != nil || ok || len(s.Ambiguity) == 0 {
			t.Errorf("%s went unchallenged", name)
		}
		if len(r.Events) > 0 && s.Total.PromptBytes != 647 {
			t.Errorf("%s erased measured cost", name)
		}
	}
	for rev, want := range map[string]bool{revision + "-dirty": true, "": false, "release": false, revision[:9]: false} {
		r := handoff(t)
		r.Revision = rev
		var out bytes.Buffer
		if run([]string{rev, save(t, r)}, &out) != want {
			t.Errorf("incorrect revision validation for %q", rev)
		}
	}
}

func TestFailedWorkAndContinuation(t *testing.T) {
	t.Parallel()
	failed := handoff(t)
	failed.Passed = false
	failed.Failure = "verdict rejected: failed check \"blocked\""
	failed.Checks[0].Pass = false
	failed.Events[6].Outcome = "failed"
	failed.Time, _ = timeline.Summarize(failed.Events)
	var out bytes.Buffer
	if run([]string{revision, save(t, failed), save(t, handoff(t))}, &out) {
		t.Fatal("one success hid the failure")
	}
	var first, second summary
	dec := json.NewDecoder(&out)
	if dec.Decode(&first) != nil || dec.Decode(&second) != nil || second.Verdict != "pass" ||
		first.Verdict != "fail" || first.Failure != failed.Failure || len(first.Ambiguity) != 0 ||
		first.Total.FailedPrompts != 1 || first.Total.PromptBytes != 647 || first.Total.CommandBytes != 194 {
		t.Fatalf("lost failed work or conflated failure with ambiguity: %+v %+v", first, second)
	}
}

func TestMalformedJSON(t *testing.T) {
	t.Parallel()
	path := save(t, handoff(t))
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{string(data) + "{}", string(data[:len(data)-1]), `{"Passed":false,` + string(data[1:]), `{"provider":{"spend":1},` + string(data[1:])} {
		if err := os.WriteFile(path, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if run([]string{revision, path}, &out) || !bytes.Contains(out.Bytes(), []byte(`"verdict":"unknown"`)) {
			t.Errorf("ambiguous input treated as a Journey report")
		}
	}
}

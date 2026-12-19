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

func TestMisattributedWork(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func([]journeys.Event){
		"absent attempt":    func(es []journeys.Event) { es[0].Attempt = "" },
		"unlaunched":        func(es []journeys.Event) { es[1].Attempt = "ghost"; es[4].Attempt = "ghost" },
		"repeated launch":   func(es []journeys.Event) { es[7].Attempt = es[0].Attempt },
		"role substitution": func(es []journeys.Event) { es[2].Role = "planner"; es[3].Role = "planner" },
		"host substitution": func(es []journeys.Event) { es[1].Host = "other" },
		"wrong reply":       func(es []journeys.Event) { es[3].Name = "git" },
		"unmatched reply":   func(es []journeys.Event) { es[3].Cause = "absent" },
		"foreign cause":     func(es []journeys.Event) { es[3].Cause, es[4].Cause = es[4].Cause, es[3].Cause },
		"no outcome":        func(es []journeys.Event) { es[3].Outcome = "" },
		"invalid phase":     func(es []journeys.Event) { es[2].Phase = "begin" },
		"negative bytes":    func(es []journeys.Event) { es[1].Bytes = -1 },
		"extra bytes":       func(es []journeys.Event) { es[4].Bytes = 100 },
		"gap":               func(es []journeys.Event) { es[3].Seq++ },
		"no ID":             func(es []journeys.Event) { es[3].ID = "" },
		"duplicate ID":      func(es []journeys.Event) { es[3].ID = es[2].ID },
		"missing role":      func(es []journeys.Event) { es[7].Role = "" },
	} {
		r := handoff(t)
		change(r.Events)
		// A self-consistent timing summary alone cannot prove attempt attribution.
		r.Time, _ = timeline.Summarize(r.Events)
		var out bytes.Buffer
		ok := run([]string{revision, save(t, r)}, &out)
		var s summary
		if err := json.Unmarshal(out.Bytes(), &s); err != nil || ok || len(s.Ambiguity) == 0 || s.Verdict != "pass" {
			t.Errorf("%s: failed to distinguish ambiguity from reported verdict", name)
		}
	}
}

func TestInterruptedCommand(t *testing.T) {
	t.Parallel()
	r := handoff(t)
	r.Passed, r.Failure, r.Checks = false, "lost child peer env start", nil
	r.Events = r.Events[:3]
	r.Time, _ = timeline.Summarize(r.Events)
	var out bytes.Buffer
	if run([]string{revision, save(t, r)}, &out) {
		t.Fatal("interruption passed")
	}
	var s summary
	if err := json.Unmarshal(out.Bytes(), &s); err != nil || len(s.Ambiguity) == 0 || s.Verdict != "fail" ||
		s.Total.Starts != 1 || s.Total.Prompts != 1 || s.Total.PromptBytes != 48 ||
		s.Total.Commands != 1 || s.Total.FailedCommands != 0 {
		t.Fatalf("interrupted work lost or reported as definite failure: %s", &out)
	}
}

func TestSeparateAttempts(t *testing.T) {
	t.Parallel()
	r := handoff(t)
	r.Events[7].Role = "director"
	r.Events[6].Outcome = "failed"
	r.Time, _ = timeline.Summarize(r.Events)
	var out bytes.Buffer
	run([]string{revision, save(t, r)}, &out)
	var got struct {
		Attempts map[string]struct {
			Role                                                      string
			Starts, Prompts, FailedPrompts, PromptBytes, CommandBytes int
		}
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	a, b := got.Attempts["process-1"], got.Attempts["process-2"]
	if a.Role != "director" || a.FailedPrompts != 1 || a.PromptBytes != 647 || a.CommandBytes != 194 ||
		b.Role != "director" || b.Starts != 1 || b.Prompts != 0 {
		t.Fatalf("failed and subsequent starts not individually visible: %s", &out)
	}
}

func TestAssessmentBytesArePartOfCommandOutput(t *testing.T) {
	t.Parallel()
	r := handoff(t)
	r.Events[3].Outcome = "ok"
	page := journeys.Event{
		Source:  "observer",
		Seq:     2,
		ID:      "page",
		Role:    "director",
		Attempt: "process-1",
		Kind:    journeys.Protocol,
		Name:    "assessment-page",
		Bytes:   194,
		Outcome: "question",
		Elapsed: r.Events[len(r.Events)-1].Elapsed,
	}
	r.Events = append(r.Events, page)
	for _, attemptID := range []string{"process-1", "process-2"} {
		r.Events[len(r.Events)-1].Attempt = attemptID
		r.Time, _ = timeline.Summarize(r.Events)
		var out bytes.Buffer
		ok := run([]string{revision, save(t, r)}, &out)
		var got struct {
			AssessmentPages, AssessmentBytes int
			Total                            struct{ CommandBytes, CommandReplies int }
		}
		if err := json.Unmarshal(out.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if ok != (attemptID == "process-1") || got.Total.CommandBytes != 194 || got.Total.CommandReplies != 1 ||
			(ok && (got.AssessmentPages != 1 || got.AssessmentBytes != 194)) {
			t.Errorf("incorrect reply attribution on %s: %s", attemptID, &out)
		}
	}
}

func TestOfflineWorkSpecialist(t *testing.T) {
	t.Parallel()
	report := handoff(t)
	const specialist = "orrery-reviewer-test_parsimony"
	for i, event := range report.Events {
		if event.Role == "director" {
			report.Events[i].Role = specialist
		}
	}
	got := measure(report)
	if len(got.Ambiguity) != 0 || got.Roles[specialist].Prompts != 2 || got.Total.Commands != 1 {
		t.Fatalf("miscounted specialist work: %+v", got)
	}
	report.Events[0].Role = "not a role"
	if len(measure(report).Ambiguity) == 0 {
		t.Fatal("accepted a malformed role")
	}
}

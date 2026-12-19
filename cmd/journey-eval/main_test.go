package main

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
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
	return handoffWith(t)
}

// handoffWith is handoff with extra events recorded after all of its own.
func handoffWith(t *testing.T, extra ...journeys.Event) timeline.Evidence {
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
	for _, e := range extra {
		log.Emit(e)
	}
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
		Dirty                                bool
		Checks                               map[string]bool
		Ambiguity                            []string
		ElapsedNs                            int64
		Roles                                map[string]map[string]int
		Total, GoTests, ProofFacts           map[string]int
		Proof                                json.RawMessage
		GateObservation                      string
		OwnerAcceptances                     int
		Provider                             map[string]any
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Scenario != "handoff" || got.Revision != revision || got.Dirty || got.Verdict != "pass" ||
		got.Failure != "" || !got.Checks["blocked"] || len(got.Ambiguity) != 0 || got.ElapsedNs != 1e9 {
		t.Errorf("incorrect verdict or provenance: %s", &out)
	}
	d := got.Roles["director"]
	if d["starts"] != 1 || d["prompts"] != 2 || d["promptBytes"] != 647 || d["commands"] != 1 ||
		d["failedCommands"] != 1 || d["commandBytes"] != 194 || got.Roles["planner"]["starts"] != 1 ||
		got.Total["starts"] != 2 || got.Total["commands"] != 1 || got.GoTests["merge-gate"] != 1 ||
		got.ProofFacts["merge-blocked"] != 1 || got.OwnerAcceptances != 1 {
		t.Errorf("work was lost or double counted: %s", &out)
	}
	// No gate observer: the launches are unknown, not zero, and the report remains valid.
	if string(got.Proof) != "null" || got.GateObservation != "absent" {
		t.Errorf("a proof fact or absent observation counted as launches: %s", &out)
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

// Only launches the gate observer saw, closed by its ok status, are counted in proof. Without an observer, or after a
// failed observation, the count is unknown (null). An unclosed, repeated or malformed observation is ambiguous.
func TestGateObservation(t *testing.T) {
	t.Parallel()
	gate := func(name, phase, outcome string) journeys.Event {
		return journeys.Event{Source: "gate-observer", Kind: journeys.Proof, Name: name, Phase: phase, Outcome: outcome}
	}
	launch := func(name string) journeys.Event { return gate(name, "observed", "") }
	status := func(outcome string) journeys.Event { return gate("gate-observation", "end", outcome) }
	observed := []journeys.Event{launch("changed-package-gate"), launch("package-gate"), launch("recipe-discovery"),
		launch("recipe-run"), launch("recipe-run")}
	attributed := launch("recipe-run")
	attributed.Attempt = "process-1"
	command := launch("package-gate")
	command.Kind = journeys.Command
	facts := map[string]int{"merge-blocked": 1}
	cases := []struct {
		name   string
		events []journeys.Event
		edit   func([]journeys.Event)
		status string
		proof  map[string]int // nil is unknown
		facts  map[string]int
	}{
		{name: "absent", status: "absent"},
		{name: "observed", events: slices.Concat(observed, []journeys.Event{status("ok")}), status: "ok",
			proof: map[string]int{"changed-package-gate": 1, "package-gate": 1, "recipe-discovery": 1,
				"recipe-run": 2, "unknown-proof-command": 0}},
		{name: "none launched", events: []journeys.Event{status("ok")}, status: "ok",
			proof: map[string]int{"changed-package-gate": 0, "package-gate": 0, "recipe-discovery": 0,
				"recipe-run": 0, "unknown-proof-command": 0}},
		{name: "failed", events: []journeys.Event{status("failed")}, status: "failed"},
		{name: "another source", status: "absent", events: []journeys.Event{
			{Source: "verifier", Kind: journeys.Proof, Name: "recipe-run", Phase: "observed"}},
			facts: map[string]int{"merge-blocked": 1, "recipe-run": 1}},
		{name: "unclosed", events: observed, status: "invalid"},
		{name: "launch after status", events: []journeys.Event{status("ok"), launch("recipe-run")}, status: "invalid"},
		{name: "launch with failure", events: []journeys.Event{launch("package-gate"), status("failed")},
			status: "invalid"},
		{name: "repeated status", events: []journeys.Event{status("ok"), status("ok")}, status: "invalid"},
		{name: "unknown launch", events: []journeys.Event{launch("recipe-list"), status("ok")}, status: "invalid"},
		{name: "unknown outcome", events: []journeys.Event{status("maybe")}, status: "invalid"},
		{name: "launch outcome", events: []journeys.Event{gate("recipe-run", "observed", "ok"), status("ok")},
			status: "invalid"},
		{name: "attributed launch", events: []journeys.Event{attributed, status("ok")}, status: "invalid"},
		{name: "other kind", events: []journeys.Event{command, status("ok")}, status: "invalid"},
		{name: "dropped launch", events: slices.Concat(observed, []journeys.Event{status("ok")}), status: "invalid",
			edit: func(es []journeys.Event) {
				i := slices.IndexFunc(es, func(e journeys.Event) bool { return e.Source == "gate-observer" })
				es[i].Seq = 0
			}},
	}
	for _, c := range cases {
		r := handoffWith(t, c.events...)
		if c.edit != nil {
			c.edit(r.Events)
			r.Time, _ = timeline.Summarize(r.Events)
		}
		var out bytes.Buffer
		ok := run([]string{revision, save(t, r)}, &out)
		var got struct {
			Proof           json.RawMessage
			ProofFacts      map[string]int
			GateObservation string
			Ambiguity       []string
		}
		if err := json.Unmarshal(out.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		valid := c.status != "invalid"
		if ok != valid || (len(got.Ambiguity) == 0) != valid || got.GateObservation != c.status {
			t.Errorf("%s: wrong observation status or ambiguity: %s", c.name, &out)
		}
		var proof map[string]int
		if err := json.Unmarshal(got.Proof, &proof); err != nil || (c.proof == nil) != (string(got.Proof) == "null") ||
			!maps.Equal(proof, c.proof) {
			t.Errorf("%s: proof %s, want %v", c.name, got.Proof, c.proof)
		}
		if c.facts == nil {
			c.facts = facts
		}
		if !maps.Equal(got.ProofFacts, c.facts) {
			t.Errorf("%s: proof facts %v, want %v", c.name, got.ProofFacts, c.facts)
		}
	}
}

// Rulings and kinds the evaluator does not know are counted rather than dropped, apart from peer work, and a dirty
// revision is marked.
func TestRulingsUnknownKindsAndDirty(t *testing.T) {
	t.Parallel()
	r := handoffWith(t,
		journeys.Event{Source: "reviewer", Kind: journeys.Ruling, Name: "finding-review", Outcome: "fails"},
		journeys.Event{Source: "peer", Kind: journeys.Ruling, Name: "choice", Attempt: "process-1", Role: "director"},
		journeys.Event{Source: "reviewer", Kind: journeys.Ruling, Name: "finding-review", Outcome: "holds"},
		journeys.Event{Source: "observer", Kind: "telemetry", Name: "sample"},
	)
	r.Revision += "-dirty"
	var out bytes.Buffer
	ok := run([]string{revision + "-dirty", save(t, r)}, &out)
	var got struct {
		Dirty        bool
		Rulings      map[string]int
		UnknownKinds int
		Total        work
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !ok || !got.Dirty || got.UnknownKinds != 1 || got.Total.Starts != 2 || got.Total.Prompts != 2 ||
		!maps.Equal(got.Rulings, map[string]int{"finding-review": 2, "choice": 1}) {
		t.Errorf("rulings, unknown kinds or dirty marker lost: %s", &out)
	}
}

package registry_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/observe"
	"github.com/joshsymonds/orrery/internal/journeys/registry"
)

const (
	wantVersion = 1
	revision    = "0123456789abcdef0123456789abcdef01234567"
	// rawSecret stands for error text and payloads a report must never carry.
	rawSecret = "private-token-a1b2"
)

// stubRecorder is the minimal Recorder the synthetic cases need: an ordered,
// copied event stream with per-source sequence numbers and a real Await.
type stubRecorder struct {
	mu      sync.Mutex
	events  []journeys.Event
	seq     map[string]uint64
	changed chan struct{}
}

func newStubRecorder() *stubRecorder {
	return &stubRecorder{seq: map[string]uint64{}, changed: make(chan struct{})}
}

func copyEvent(e journeys.Event) journeys.Event {
	e.Data = slices.Clone(e.Data)
	if e.Logical != nil {
		logical := *e.Logical
		e.Logical = &logical
	}
	return e
}

func (r *stubRecorder) Emit(e journeys.Event) journeys.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seq[e.Source]++
	e.Seq = r.seq[e.Source]
	e = copyEvent(e)
	r.events = append(r.events, e)
	close(r.changed)
	r.changed = make(chan struct{})
	return copyEvent(e)
}

func (r *stubRecorder) Snapshot() []journeys.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]journeys.Event, len(r.events))
	for i, e := range r.events {
		out[i] = copyEvent(e)
	}
	return out
}

func (r *stubRecorder) Await(ctx context.Context, match func(journeys.Event) bool) (journeys.Event, error) {
	for {
		r.mu.Lock()
		for _, e := range r.events {
			if match(e) {
				r.mu.Unlock()
				return copyEvent(e), nil
			}
		}
		wake := r.changed
		r.mu.Unlock()
		select {
		case <-ctx.Done():
			return journeys.Event{}, ctx.Err()
		case <-wake:
		}
	}
}

// stageLog records which scenario stages ran, in order.
type stageLog struct {
	mu     sync.Mutex
	stages []string
}

func (l *stageLog) add(stage string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.stages = append(l.stages, stage)
}

func (l *stageLog) list() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.stages)
}

func (l *stageLog) count(stage string) int {
	n := 0
	for _, s := range l.list() {
		if s == stage {
			n++
		}
	}
	return n
}

// declared is a registry entry whose stages do nothing; Select never runs them.
func declared(name string, smoke bool) journeys.Scenario {
	return journeys.Scenario{
		Name:     name,
		Smoke:    smoke,
		Required: []string{"output"},
		Setup:    func(context.Context, journeys.Recorder) error { return nil },
		Actor:    func(context.Context, journeys.Recorder) error { return nil },
		Verdict:  func([]journeys.Event) []journeys.Check { return []journeys.Check{{Name: "output", Pass: true}} },
		Cleanup:  func(context.Context) error { return nil },
	}
}

// passing is a runnable case that logs each stage and records one event from
// setup and one from the actor, and whose verdict passes its one check.
func passing(log *stageLog) journeys.Scenario {
	return journeys.Scenario{
		Name:     "session-edit",
		Required: []string{"output"},
		Setup: func(_ context.Context, rec journeys.Recorder) error {
			log.add("setup")
			rec.Emit(journeys.Event{Source: "fixture", Kind: journeys.Process, Name: "start-origin", Phase: "end"})
			return nil
		},
		Actor: func(_ context.Context, rec journeys.Recorder) error {
			log.add("actor")
			rec.Emit(journeys.Event{Source: "peer", Kind: journeys.Tool, Name: "edit-file", Phase: "end"})
			return nil
		},
		Verdict: func([]journeys.Event) []journeys.Check {
			log.add("verdict")
			return []journeys.Check{{Name: "output", Pass: true}}
		},
		Cleanup: func(context.Context) error {
			log.add("cleanup")
			return nil
		},
	}
}

func scenarioNames(scenarios []journeys.Scenario) []string {
	out := make([]string, 0, len(scenarios))
	for _, s := range scenarios {
		out = append(out, s.Name)
	}
	return out
}

func eventNames(events []journeys.Event) []string {
	out := make([]string, 0, len(events))
	for _, e := range events {
		out = append(out, e.Name)
	}
	return out
}

// requireSanitizedFailure checks the report boundary of a failed result.
func requireSanitizedFailure(t *testing.T, res journeys.Result, stage string) {
	t.Helper()
	if res.Passed {
		t.Fatalf("result passed: %+v", res)
	}
	if res.Version != wantVersion || res.Revision != revision {
		t.Errorf("version %d revision %q, want %d %q", res.Version, res.Revision, wantVersion, revision)
	}
	if !strings.Contains(res.Failure, stage) {
		t.Errorf("failure %q does not identify stage %q", res.Failure, stage)
	}
	report, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res.Failure, rawSecret) || strings.Contains(string(report), rawSecret) {
		t.Errorf("raw error or payload reached the report: %s", report)
	}
}

func TestSelectNilChoosesSmokeInDeclarationOrder(t *testing.T) {
	t.Parallel()
	all := []journeys.Scenario{
		declared("delivery-happy", true),
		declared("conversation-dropped-stream", false),
		declared("conversation-happy", true),
	}
	got, err := registry.Select(all, nil)
	if err != nil {
		t.Fatal(err)
	}
	if names := scenarioNames(got); !slices.Equal(names, []string{"delivery-happy", "conversation-happy"}) {
		t.Fatalf("selected %v", names)
	}
}

func TestSelectKeepsDeclarationOrder(t *testing.T) {
	t.Parallel()
	all := []journeys.Scenario{
		declared("runtime-session", true),
		declared("runtime-isolation", false),
		declared("conversation-happy", true),
	}
	got, err := registry.Select(all, []string{"conversation-happy", "runtime-isolation"})
	if err != nil {
		t.Fatal(err)
	}
	if names := scenarioNames(got); !slices.Equal(names, []string{"runtime-isolation", "conversation-happy"}) {
		t.Fatalf("selected %v", names)
	}
}

func TestSelectRejectsBadSelections(t *testing.T) {
	t.Parallel()
	all := []journeys.Scenario{declared("runtime-session", true), declared("runtime-isolation", false)}
	for name, selection := range map[string][]string{
		"explicit empty": {},
		"unknown":        {"runtime-session", "runtime-missing"},
		"duplicate":      {"runtime-session", "runtime-session"},
		"blank":          {""},
		"upper case":     {"Runtime-session"},
		"underscore":     {"runtime_session"},
		"leading dash":   {"-runtime-session"},
		"trailing dash":  {"runtime-session-"},
		"double dash":    {"runtime--session"},
		"space":          {"runtime session"},
		"padded":         {" runtime-session"},
		"slash":          {"runtime/session"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got, err := registry.Select(all, selection); err == nil {
				t.Fatalf("selection %q accepted: %v", selection, scenarioNames(got))
			}
		})
	}
}

func TestSelectRejectsBadRegistry(t *testing.T) {
	t.Parallel()
	withChecks := func(name string, checks ...string) journeys.Scenario {
		s := declared(name, true)
		s.Required = checks
		return s
	}
	for name, bad := range map[string]journeys.Scenario{
		"blank case":       declared("", true),
		"upper case":       declared("Runtime-broken", true),
		"underscore case":  declared("runtime_broken", true),
		"double dash case": declared("runtime--broken", true),
		"blank proof":      withChecks("runtime-broken", "output", ""),
		"upper proof":      withChecks("runtime-broken", "Output"),
		"underscore proof": withChecks("runtime-broken", "git_commit"),
		"repeated proof":   withChecks("runtime-broken", "output", "output"),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			all := []journeys.Scenario{declared("runtime-session", true), bad}
			if got, err := registry.Select(all, nil); err == nil {
				t.Errorf("smoke selection accepted registry: %v", scenarioNames(got))
			}
			if got, err := registry.Select(all, []string{"runtime-session"}); err == nil {
				t.Errorf("explicit selection accepted registry: %v", scenarioNames(got))
			}
		})
	}
	t.Run("duplicate case", func(t *testing.T) {
		t.Parallel()
		all := []journeys.Scenario{
			declared("runtime-session", true),
			declared("runtime-isolation", false),
			declared("runtime-session", false),
		}
		if got, err := registry.Select(all, nil); err == nil {
			t.Errorf("smoke selection accepted duplicate: %v", scenarioNames(got))
		}
		if got, err := registry.Select(all, []string{"runtime-isolation"}); err == nil {
			t.Errorf("explicit selection accepted duplicate: %v", scenarioNames(got))
		}
	})
}

func TestSelectFailsWhenNothingRuns(t *testing.T) {
	t.Parallel()
	if got, err := registry.Select(nil, nil); err == nil {
		t.Errorf("empty registry selected %v", scenarioNames(got))
	}
	if got, err := registry.Select([]journeys.Scenario{declared("runtime-isolation", false)}, nil); err == nil {
		t.Errorf("registry without smoke cases selected %v", scenarioNames(got))
	}
}

func TestRunPassesThroughStagesAndRecordedVerdict(t *testing.T) {
	t.Parallel()
	log := &stageLog{}
	rec := newStubRecorder()
	scenario := passing(log)
	var seen []journeys.Event
	scenario.Verdict = func(events []journeys.Event) []journeys.Check {
		log.add("verdict")
		seen = events
		if !reflect.DeepEqual(events, rec.Snapshot()) {
			t.Errorf("verdict saw %v, recorder holds %v", eventNames(events), eventNames(rec.Snapshot()))
		}
		return []journeys.Check{{Name: "output", Pass: true}}
	}

	res := registry.Run(t.Context(), revision, scenario, rec)

	if !res.Passed || res.Failure != "" {
		t.Fatalf("result failed: %+v", res)
	}
	if res.Version != wantVersion || res.Name != "session-edit" || res.Revision != revision {
		t.Errorf("result identity %d %q %q", res.Version, res.Name, res.Revision)
	}
	stages := slices.DeleteFunc(log.list(), func(s string) bool { return s == "verdict" })
	if !slices.Equal(stages, []string{"setup", "actor", "cleanup"}) {
		t.Errorf("stages ran %v", log.list())
	}
	if log.count("verdict") != 1 {
		t.Errorf("verdict ran %d times", log.count("verdict"))
	}
	setup, actor := slices.Index(eventNames(seen), "start-origin"), slices.Index(eventNames(seen), "edit-file")
	if setup < 0 || actor < setup {
		t.Errorf("verdict events %v lack setup then actor observation", eventNames(seen))
	}
	if !slices.Contains(eventNames(res.Events), "edit-file") {
		t.Errorf("result events %v", eventNames(res.Events))
	}
	if !slices.Equal(res.Checks, []journeys.Check{{Name: "output", Pass: true}}) {
		t.Errorf("result checks %v", res.Checks)
	}
}

func TestRunRequiresDependencies(t *testing.T) {
	t.Parallel()
	for name, mutate := range map[string]func(*journeys.Scenario, *journeys.Recorder, *string){
		"recorder": func(_ *journeys.Scenario, rec *journeys.Recorder, _ *string) { *rec = nil },
		"revision": func(_ *journeys.Scenario, _ *journeys.Recorder, rev *string) { *rev = "" },
		"setup":    func(s *journeys.Scenario, _ *journeys.Recorder, _ *string) { s.Setup = nil },
		"actor":    func(s *journeys.Scenario, _ *journeys.Recorder, _ *string) { s.Actor = nil },
		"verdict":  func(s *journeys.Scenario, _ *journeys.Recorder, _ *string) { s.Verdict = nil },
		"cleanup":  func(s *journeys.Scenario, _ *journeys.Recorder, _ *string) { s.Cleanup = nil },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			log := &stageLog{}
			scenario := passing(log)
			var rec journeys.Recorder = newStubRecorder()
			rev := revision
			mutate(&scenario, &rec, &rev)

			res := registry.Run(t.Context(), rev, scenario, rec)

			if res.Passed || res.Failure == "" || res.Version != wantVersion {
				t.Fatalf("missing %s accepted: %+v", name, res)
			}
			if ran := log.list(); len(ran) != 0 {
				t.Errorf("missing %s still ran %v", name, ran)
			}
		})
	}
}

func TestRunFailsIncompleteVerdicts(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		required []string
		observed []journeys.Check
	}{
		"missing":    {[]string{"output", "commit"}, []journeys.Check{{Name: "output", Pass: true}}},
		"failed":     {[]string{"output"}, []journeys.Check{{Name: "output"}}},
		"unexpected": {[]string{"output"}, []journeys.Check{{Name: "output", Pass: true}, {Name: "stray", Pass: true}}},
		"repeated":   {[]string{"output"}, []journeys.Check{{Name: "output", Pass: true}, {Name: "output", Pass: true}}},
		"undeclared": {nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			log := &stageLog{}
			scenario := passing(log)
			scenario.Required = tc.required
			scenario.Verdict = func([]journeys.Event) []journeys.Check { return tc.observed }

			res := registry.Run(t.Context(), revision, scenario, newStubRecorder())

			if res.Passed || res.Failure == "" {
				t.Fatalf("%s verdict passed: %+v", name, res)
			}
			passed := map[string]bool{}
			for _, c := range tc.observed {
				passed[c.Name] = passed[c.Name] || c.Pass
			}
			for _, c := range res.Checks {
				if c.Pass && !passed[c.Name] {
					t.Errorf("result reports unobserved check %q as passed", c.Name)
				}
			}
			if log.count("cleanup") != 1 {
				t.Errorf("cleanup ran %d times", log.count("cleanup"))
			}
		})
	}
}

func TestRunCleansUpAfterStageFailure(t *testing.T) {
	t.Parallel()
	t.Run("setup", func(t *testing.T) {
		t.Parallel()
		log := &stageLog{}
		scenario := passing(log)
		scenario.Setup = func(_ context.Context, rec journeys.Recorder) error {
			log.add("setup")
			rec.Emit(journeys.Event{Source: "fixture", Kind: journeys.Process, Name: "start-origin", Phase: "start"})
			return errors.New("dial /home/user/" + rawSecret + ": refused")
		}

		res := registry.Run(t.Context(), revision, scenario, newStubRecorder())

		requireSanitizedFailure(t, res, "setup")
		if !strings.Contains(res.Failure, "start-origin") {
			t.Errorf("failure %q lost the last observation", res.Failure)
		}
		if log.count("actor") != 0 || log.count("cleanup") != 1 {
			t.Errorf("stages ran %v", log.list())
		}
		if !slices.Contains(eventNames(res.Events), "start-origin") {
			t.Errorf("result events %v", eventNames(res.Events))
		}
	})
	t.Run("actor", func(t *testing.T) {
		t.Parallel()
		log := &stageLog{}
		scenario := passing(log)
		scenario.Actor = func(_ context.Context, rec journeys.Recorder) error {
			log.add("actor")
			rec.Emit(journeys.Event{Source: "peer", Kind: journeys.Tool, Name: "open-file", Phase: "end"})
			rec.Emit(journeys.Event{
				Source: "peer", Kind: journeys.Tool, Name: "edit-file", Phase: "start", Data: []byte(rawSecret),
			})
			return errors.New("tool exchange: " + rawSecret)
		}

		res := registry.Run(t.Context(), revision, scenario, newStubRecorder())

		requireSanitizedFailure(t, res, "actor")
		if !strings.Contains(res.Failure, "edit-file") {
			t.Errorf("failure %q lost the last observation", res.Failure)
		}
		if log.count("cleanup") != 1 {
			t.Errorf("stages ran %v", log.list())
		}
		if names := eventNames(
			res.Events,
		); !slices.Contains(names, "open-file") ||
			!slices.Contains(names, "edit-file") {
			t.Errorf("result events %v", names)
		}
	})
	t.Run("cleanup", func(t *testing.T) {
		t.Parallel()
		log := &stageLog{}
		scenario := passing(log)
		scenario.Cleanup = func(context.Context) error {
			log.add("cleanup")
			return errors.New("remove /home/user/" + rawSecret + ": busy")
		}

		res := registry.Run(t.Context(), revision, scenario, newStubRecorder())

		requireSanitizedFailure(t, res, "cleanup")
		if log.count("cleanup") != 1 {
			t.Errorf("stages ran %v", log.list())
		}
	})
}

func TestRunCleansUpWithIndependentContextOnCancel(t *testing.T) {
	t.Parallel()
	for _, stage := range []string{"setup", "actor"} {
		t.Run(stage, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			log := &stageLog{}
			scenario := passing(log)
			interrupt := func(ctx context.Context, rec journeys.Recorder) error {
				log.add(stage)
				rec.Emit(journeys.Event{Source: "peer", Kind: journeys.Barrier, Name: "wait-start", Phase: "start"})
				cancel()
				if err := ctx.Err(); err != nil {
					return err
				}
				t.Errorf("%s context survived cancellation of the run's context", stage)
				return errors.New("stage context was not canceled")
			}
			if stage == "setup" {
				scenario.Setup = interrupt
			} else {
				scenario.Actor = interrupt
			}
			var cleanupErr error
			scenario.Cleanup = func(cleanupCtx context.Context) error {
				log.add("cleanup")
				cleanupErr = cleanupCtx.Err()
				return nil
			}

			res := registry.Run(ctx, revision, scenario, newStubRecorder())

			requireSanitizedFailure(t, res, stage)
			if log.count("cleanup") != 1 {
				t.Fatalf("stages ran %v", log.list())
			}
			if cleanupErr != nil {
				t.Errorf("cleanup received a finished context: %v", cleanupErr)
			}
			if stage == "setup" && log.count("actor") != 0 {
				t.Errorf("actor ran after canceled setup: %v", log.list())
			}
			if !strings.Contains(res.Failure, "wait-start") {
				t.Errorf("failure %q lost the last observation", res.Failure)
			}
		})
	}
}

// TestRunBoundsCleanup checks that cleanup always runs under a bound of its own. The run's cancellation does not reach
// it, and a stalled cleanup cannot hold back the report the world's parent is waiting for.
func TestRunBoundsCleanup(t *testing.T) {
	t.Parallel()
	for name, cancelRun := range map[string]bool{"finished run": false, "canceled run": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			scenario := passing(&stageLog{})
			if cancelRun {
				scenario.Actor = func(actorCtx context.Context, _ journeys.Recorder) error {
					cancel()
					return actorCtx.Err()
				}
			}
			var ran, bounded, live bool
			scenario.Cleanup = func(cleanupCtx context.Context) error {
				_, bounded = cleanupCtx.Deadline()
				ran, live = true, cleanupCtx.Err() == nil
				return nil
			}

			registry.Run(ctx, revision, scenario, newStubRecorder())

			if !ran {
				t.Fatal("cleanup did not run")
			}
			if !bounded {
				t.Error("cleanup ran with no bound")
			}
			if !live {
				t.Error("cleanup received a finished context")
			}
		})
	}
}

// TestRunNamesForcedCleanupCulprit checks that a cleanup that had to force a process down fails the run and names that
// process by its synthetic labels, through the runner's own teardown bracket, without raw error text or payload.
func TestRunNamesForcedCleanupCulprit(t *testing.T) {
	t.Parallel()
	rec := newStubRecorder()
	scenario := passing(&stageLog{})
	scenario.Cleanup = func(context.Context) error {
		rec.Emit(journeys.Event{
			Source: "fixture", Kind: journeys.Process, Name: "holder", Phase: "exit", Outcome: "killed",
			Data: []byte(rawSecret),
		})
		return errors.New("fixture: holder did not stop: " + rawSecret)
	}

	res := registry.Run(t.Context(), revision, observe.Measure(scenario, rec), rec)

	requireSanitizedFailure(t, res, "cleanup failed")
	if !strings.Contains(res.Failure, "holder exit killed") {
		t.Errorf("failure %q does not name the process cleanup forced", res.Failure)
	}
	if strings.Contains(res.Failure, "runner#") {
		t.Errorf("failure %q names the runner's stage bracket instead of the culprit", res.Failure)
	}
}

// TestRunNamesLastMeaningfulObservation checks that the runner's own stage brackets, which observe.Measure records
// after the stage returns, never replace the last observation the failed stage itself made.
func TestRunNamesLastMeaningfulObservation(t *testing.T) {
	t.Parallel()
	for _, stage := range []string{"setup", "actor"} {
		t.Run(stage, func(t *testing.T) {
			t.Parallel()
			rec := newStubRecorder()
			scenario := passing(&stageLog{})
			fail := func(_ context.Context, r journeys.Recorder) error {
				r.Emit(journeys.Event{
					Source: "peer", Kind: journeys.Tool, Name: "edit-file", Phase: "start", Data: []byte(rawSecret),
				})
				return errors.New("tool exchange: " + rawSecret)
			}
			if stage == "setup" {
				scenario.Setup = fail
			} else {
				scenario.Actor = fail
			}

			res := registry.Run(t.Context(), revision, observe.Measure(scenario, rec), rec)

			requireSanitizedFailure(t, res, stage+" failed")
			if !strings.Contains(res.Failure, "peer#1 tool edit-file start") {
				t.Errorf("failure %q lost the stage's last observation", res.Failure)
			}
			if strings.Contains(res.Failure, "runner#") {
				t.Errorf("failure %q names the runner's stage bracket", res.Failure)
			}
		})
	}
}

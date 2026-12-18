package timeline

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/journeys"
)

const sec = time.Second

func ptr(d time.Duration) *time.Duration { return &d }

func start(kind journeys.Kind, id, source, name string, at time.Duration) journeys.Event {
	return journeys.Event{ID: id, Source: source, Kind: kind, Name: name, Phase: "start", Elapsed: at}
}

func end(id, cause, source, name, outcome string, at time.Duration) journeys.Event {
	return journeys.Event{
		ID: id, Cause: cause, Source: source, Kind: journeys.Process, Name: name, Phase: "end",
		Outcome: outcome, Elapsed: at,
	}
}

func attempt(e journeys.Event, role, id, host string) journeys.Event {
	e.Role, e.Attempt, e.Model, e.Harness, e.Host = role, id, "example-model", "claude", host
	return e
}

// prompt is an instant event inside an attempt. Its body stays private; only its size is measured.
func prompt(id, cause, source, attemptID string, size int, at time.Duration) journeys.Event {
	e := journeys.Event{
		ID: id, Cause: cause, Source: source, Kind: journeys.Prompt, Name: "turn", Elapsed: at,
		Bytes: size, Data: []byte("example-prompt-body"),
	}
	return attempt(e, "writer", attemptID, "")
}

// A writer attempt is interrupted and retried on another host while a proof overlaps the retry. Two ends have no
// recorded start. Every Elapsed is the recorder's clock, so all spans are comparable on it.
func TestSummarizeMeasuresOverlappingTraceWithRetry(t *testing.T) {
	t.Parallel()
	trace := []journeys.Event{
		start(journeys.Process, "setup", "fixture", "setup", 0),
		end("setup-end", "setup", "fixture", "setup", "ok", 2*sec),
		start(journeys.Protocol, "queue", "controller", "queue", 2*sec),
		attempt(start(journeys.Process, "work-1", "peer-1", "work", 3*sec), "writer", "attempt-1", "host-1"),
		prompt("prompt-1", "work-1", "peer-1", "attempt-1", 100, 3*sec),
		end("queue-end", "queue", "controller", "queue", "ok", 4*sec),
		attempt(start(journeys.Process, "work-2", "peer-2", "work", 5*sec), "writer", "attempt-2", "host-2"),
		prompt("prompt-2", "work-2", "peer-2", "attempt-2", 140, 5*sec),
		attempt(start(journeys.Proof, "proof", "peer-3", "proof", 6*sec), "verifier", "verify-1", "host-1"),
		end("work-2-end", "work-2", "peer-2", "work", "ok", 9*sec),
		end("proof-end", "proof", "peer-3", "proof", "pass", 10*sec),
		end("lost-end", "never-recorded", "controller", "recovery", "ok", 10*sec),
		end("bare-end", "", "peer-1", "turn", "", 10*sec),
		start(journeys.Cleanup, "teardown", "fixture", "teardown", 11*sec),
		end("teardown-end", "teardown", "fixture", "teardown", "ok", 12*sec),
	}
	got, err := Summarize(trace)
	if err != nil {
		t.Fatalf("unmatched ends must be unknown, not a failure: %v", err)
	}

	// Completed spans: setup [0,2] queue [2,4] work-2 [5,9] proof [6,10] teardown [11,12]. The interrupted
	// work-1 has no extent and counts toward neither busy time nor overlap.
	if got.Wall != 12*sec || got.Busy != 10*sec || got.Overlap != 3*sec {
		t.Errorf("wall, busy, overlap = %v, %v, %v; want 12s, 10s, 3s", got.Wall, got.Busy, got.Overlap)
	}
	stages := map[string]time.Duration{
		"setup": 2 * sec, "queue": 2 * sec, "work": 4 * sec, "proof": 4 * sec, "teardown": sec,
	}
	if !reflect.DeepEqual(got.Stages, stages) {
		t.Errorf("stages = %v, want %v", got.Stages, stages)
	}
	if want := map[string]int{"writer": 2, "verifier": 1}; !reflect.DeepEqual(got.Attempts, want) {
		t.Errorf("attempts = %v, want distinct attempts by role %v", got.Attempts, want)
	}
	if got.PromptBytes != 240 || got.Interrupted != 1 || len(got.Logical) != 0 {
		t.Errorf("prompt bytes, interrupted, logical = %d, %d, %v; want 240, 1, none",
			got.PromptBytes, got.Interrupted, got.Logical)
	}
	if want := []string{"lost-end", "bare-end"}; !reflect.DeepEqual(got.Unknown, want) {
		t.Errorf("unknown = %v, want %v", got.Unknown, want)
	}

	ids := make([]string, 0, len(got.Spans))
	byID := map[string]Span{}
	for _, s := range got.Spans {
		ids = append(ids, s.ID)
		byID[s.ID] = s
	}
	if want := []string{"setup", "queue", "work-1", "work-2", "proof", "teardown"}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("spans = %v, want %v in start order", ids, want)
	}
	interrupted := Span{
		ID: "work-1", Source: "peer-1", Kind: journeys.Process, Name: "work", Stage: "work", Attempt: "attempt-1",
		Role: "writer", Model: "example-model", Harness: "claude", Host: "host-1", Start: 3 * sec,
	}
	retry := Span{
		ID: "work-2", Source: "peer-2", Kind: journeys.Process, Name: "work", Stage: "work", Attempt: "attempt-2",
		Role: "writer", Model: "example-model", Harness: "claude", Host: "host-2", Outcome: "ok",
		Start: 5 * sec, Wall: ptr(4 * sec),
	}
	for _, want := range []Span{interrupted, retry} {
		if s := byID[want.ID]; !reflect.DeepEqual(s, want) {
			t.Errorf("span %s = %+v (wall %v), want %+v (wall %v)", want.ID, s, s.Wall, want, want.Wall)
		}
	}

	report, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(report), "example-prompt-body") {
		t.Fatalf("raw payload in report: %s", report)
	}
	var parsed Summary
	if err := json.Unmarshal(report, &parsed); err != nil {
		t.Fatal(err)
	}
	if again, err := json.Marshal(parsed); err != nil || string(again) != string(report) {
		t.Fatalf("report does not round-trip: %v\n%s\n%s", err, report, again)
	}
}

// Logical offsets come from a driven clock read by an actor. They are compared only within one Source; a span whose
// ends come from different sources has no logical duration, even when the values look backwards.
func TestSummarizeKeepsLogicalTimeWithinOneSource(t *testing.T) {
	t.Parallel()
	queue := start(journeys.Protocol, "queue", "fixture", "queue", sec)
	queue.Logical = ptr(0)
	queued := end("queue-end", "queue", "fixture", "queue", "ok", 2*sec)
	queued.Logical = ptr(10 * time.Minute)
	script := start(journeys.Command, "script", "controller", "script", 2*sec)
	script.Logical = ptr(time.Hour)
	scripted := end("script-end", "script", "peer", "script", "ok", 3*sec)
	scripted.Logical = ptr(0)

	got, err := Summarize([]journeys.Event{queue, queued, script, scripted})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Spans) != 2 {
		t.Fatalf("spans = %+v, want queue and script", got.Spans)
	}
	q, s := got.Spans[0], got.Spans[1]
	if q.Wall == nil || *q.Wall != sec || q.Logical == nil || *q.Logical != 10*time.Minute {
		t.Errorf("queue wall, logical = %v, %v; want 1s measured and 10m controlled", q.Wall, q.Logical)
	}
	if s.Wall == nil || *s.Wall != sec || s.Logical != nil {
		t.Errorf("script wall, logical = %v, %v; want 1s and unavailable across sources", s.Wall, s.Logical)
	}
	if got.Wall != 2*sec {
		t.Errorf("wall = %v, want 2s on the recorder's clock", got.Wall)
	}
	advance := map[string]time.Duration{"fixture": 10 * time.Minute, "controller": 0, "peer": 0}
	if !reflect.DeepEqual(got.Logical, advance) {
		t.Errorf("logical advance = %v, want %v per source", got.Logical, advance)
	}
	if want := map[string]time.Duration{"queue": sec, "script": sec}; !reflect.DeepEqual(got.Stages, want) {
		t.Errorf("stages = %v, want %v", got.Stages, want)
	}
}

func TestSummarizeRejectsContradictoryTraces(t *testing.T) {
	t.Parallel()
	backward := start(journeys.Process, "work", "peer", "work", sec)
	backward.Logical = ptr(10 * time.Minute)
	backwardEnd := end("work-end", "work", "peer", "work", "ok", 2*sec)
	backwardEnd.Logical = ptr(5 * time.Minute)
	for name, events := range map[string][]journeys.Event{
		"duplicate id": {
			start(journeys.Process, "work", "peer", "work", 0),
			end("work", "work", "peer", "work", "ok", sec),
		},
		"end before its start": {
			start(journeys.Process, "work", "peer", "work", 5*sec),
			end("work-end", "work", "peer", "work", "ok", 3*sec),
		},
		"logical end before its start": {backward, backwardEnd},
	} {
		if got, err := Summarize(events); err == nil {
			t.Errorf("%s: summarized %+v, want an error", name, got)
		}
	}
}

func TestDeviceRetriesAreNotModelAttempts(t *testing.T) {
	t.Parallel()
	sum, err := Summarize(
		[]journeys.Event{{ID: "message", Source: "device", Kind: journeys.Protocol, Name: "send", Attempt: "2"}},
	)
	if err != nil || len(sum.Attempts) != 0 {
		t.Fatalf("device attempts leaked into model counts: %v, %v", sum.Attempts, err)
	}
}

func TestProcessExitAndFirstRequest(t *testing.T) {
	t.Parallel()
	launch := start(journeys.Process, "a", "peer", "model", 0)
	launch.Role, launch.Attempt = "writer", "process-10"
	req := start(journeys.Prompt, "b", "peer", "turn", sec)
	req.Role, req.Attempt, req.Model = "writer", launch.Attempt, "fixture-codex"
	exit := end("c", "a", "peer", "model", "exited", 3*sec)
	exit.Phase = "exit"
	report, err := Summarize([]journeys.Event{launch, req, exit})
	if err != nil || report.Interrupted != 1 || len(report.Spans) != 2 || report.Spans[0].Model != req.Model ||
		report.Spans[0].Wall == nil || *report.Spans[0].Wall != 3*sec {
		t.Fatalf("unpaired process or unidentified model %+v %v", report, err)
	}
}

func TestNativeProcessRoleFromFirstRequest(t *testing.T) {
	t.Parallel()
	launch := start(journeys.Process, "a", "peer", "model", 0)
	launch.Attempt = "p1"
	req := start(journeys.Prompt, "b", "peer", "turn", sec)
	req.Attempt, req.Role, req.Model = launch.Attempt, "writer", "fixture-writer"
	verify := start(journeys.Prompt, "c", "peer", "turn", sec)
	verify.Attempt, verify.Role, verify.Model = "p2", "verifier", "fixture-verifier"
	report, err := Summarize([]journeys.Event{launch, verify, req})
	if err != nil || len(report.Spans) != 3 || report.Spans[0].Role != req.Role || report.Spans[0].Model != req.Model ||
		report.Attempts["writer"] != 1 {
		t.Fatalf("launch missing or misattributed: %+v %v", report, err)
	}
}

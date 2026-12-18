package suite

import (
	"encoding/json"
	"maps"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/registry"
)

func TestContentionCasesRegistered(t *testing.T) {
	t.Parallel()
	want := map[string]struct {
		sad      bool
		required []string
	}{
		"fleet-contention": {false, contentionRequired},
		"fleet-stall":      {true, stallRequired},
	}
	cases := contentionCases()
	if len(cases) != len(want) {
		t.Fatalf("registered %d fleet Warden cases, want %d", len(cases), len(want))
	}
	for _, sc := range cases {
		w, ok := want[sc.Name]
		if !ok {
			t.Fatalf("unexpected case %q", sc.Name)
		}
		if sc.Smoke || sc.Sad != w.sad || !slices.Equal(sc.Groups, []string{"fleet"}) ||
			!slices.Equal(sc.Required, w.required) {
			t.Errorf("%s: smoke=%v sad=%v groups=%v required=%v", sc.Name, sc.Smoke, sc.Sad, sc.Groups, sc.Required)
		}
		if sc.Setup == nil || sc.Actor == nil || sc.Verdict == nil || sc.Cleanup == nil {
			t.Errorf("%s lacks a stage", sc.Name)
		}
	}
	if _, err := registry.Select(cases, []string{"fleet-contention", "fleet-stall"}); err != nil {
		t.Fatal(err)
	}
}

// `scripts/test-journeys prove fleet` selects the group through the shared registry.
func TestContentionCasesSelected(t *testing.T) {
	t.Parallel()
	cases, err := selectCases("fleet", true)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, sc := range cases {
		names = append(names, sc.Name)
	}
	for _, name := range []string{"fleet-join", "fleet-contention", "fleet-stall"} {
		if !slices.Contains(names, name) {
			t.Errorf("fleet selection %v lacks %s", names, name)
		}
	}
}

func TestContentionVerdict(t *testing.T) {
	t.Parallel()
	base := contentionTrace(t)
	if err := journeys.Verify(contentionRequired, contentionChecks(base)); err != nil {
		t.Fatalf("rejected a complete contention trace: %v", err)
	}
	betaRunning := boardRead(t, 6, boardEvent, "w1", waiting(alphaProject), running(betaProject, "g-beta")).Data
	bothApproved := choiceOf(t, 7, "w1", map[string]string{alphaLabel: "approve", betaLabel: "approve"}).Data
	for _, tc := range []struct {
		name, fails string
		edit        func([]journeys.Event) []journeys.Event
	}{
		{"turn before both waited", "woken", move(at(3), at(4))},
		{"answer without a board read", "board", drop(at(5), at(6))},
		{"board read by another process", "board", change(at(6), func(e *journeys.Event) { e.Attempt = "w9" })},
		{"beta not awaiting Warden", "cause", change(at(6), func(e *journeys.Event) { e.Data = betaRunning })},
		{"both approved", "choice", change(at(7), func(e *journeys.Event) { e.Data = bothApproved })},
		{"wait not carried out", "effect", move(at(16), at(9))},
		{"beta never granted", "recovery", sequence(
			drop(at(16)),
			change(at(17), func(e *journeys.Event) { e.Outcome = "canceled" }),
		)},
		{"beta granted without a second ruling", "recovery", drop(at(11), at(12), at(13), at(14), at(15))},
		{"alpha granted twice", "single-grant", insert(at(16), acquire(16, alphaLabel, "granted", ""))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertRejects(t, contentionRequired, contentionChecks(tc.edit(slices.Clone(base))), tc.fails)
		})
	}
}

func TestStallVerdict(t *testing.T) {
	t.Parallel()
	base := stallTrace(t)
	if err := journeys.Verify(stallRequired, stallChecks(base)); err != nil {
		t.Fatalf("rejected a complete stall trace: %v", err)
	}
	stopQuiet := stallReturn(t, 7, "w1", "stop", "g-quiet").Data
	letStallRun := stallReturn(t, 7, "w1", "let_run", "g-stalled").Data
	for _, tc := range []struct {
		name, fails string
		edit        func([]journeys.Event) []journeys.Event
	}{
		{"woken before the quiet run started", "woken", move(at(1), at(2))},
		{"stop without resolving argv", "board", drop(at(5), at(6))},
		{"stopped the quiet run", "cause", change(at(7), func(e *journeys.Event) { e.Data = stopQuiet })},
		{"let the stall run", "choice", change(at(7), func(e *journeys.Event) { e.Data = letStallRun })},
		{"stop not carried out", "effect", change(at(9), func(e *journeys.Event) { e.Outcome = "exit-0" })},
		{"quiet run stopped", "quiet-progress", change(at(10), func(e *journeys.Event) { e.Outcome = "stopped" })},
		{"quiet run never outlasted the point", "quiet-progress", move(at(10), at(1))},
		{"woken again for the quiet run", "settled", insert(at(10),
			turnEvent(11, "w2", "start"),
			boardRead(t, 12, boardEvent, "w2", running("", "g-quiet")),
			stallReturn(t, 13, "w2", "let_run", "g-quiet"),
			turnEvent(14, "w2", "end"),
		)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertRejects(t, stallRequired, stallChecks(tc.edit(slices.Clone(base))), tc.fails)
		})
	}
}

// R8 reports wait and recovery from the recorder's own clock, never from a
// second process's timestamps.
func TestFleetIntervals(t *testing.T) {
	t.Parallel()
	contended := contentionTrace(t)
	if got, want := contentionIntervals(contended), map[string]time.Duration{
		"wait": 13 * time.Second, "recovery": 6 * time.Second,
	}; !maps.Equal(got, want) {
		t.Errorf("contention intervals %v, want %v", got, want)
	}
	if got := contentionIntervals(drop(at(16))(slices.Clone(contended))); len(got) != 0 {
		t.Errorf("reported %v for a request never granted", got)
	}
	stalled := stallTrace(t)
	if got, want := stallIntervals(stalled), map[string]time.Duration{
		"wait": 2 * time.Second, "recovery": 7 * time.Second,
	}; !maps.Equal(got, want) {
		t.Errorf("stall intervals %v, want %v", got, want)
	}
	if got, want := stallIntervals(drop(at(9))(slices.Clone(stalled))), map[string]time.Duration{
		"wait": 2 * time.Second,
	}; !maps.Equal(got, want) {
		t.Errorf("stall intervals without the stop %v, want %v", got, want)
	}
}

// Alpha and beta wait on the Warden together. The first ruling admits alpha
// and holds beta; alpha's release brings the second ruling and beta's grant.
func contentionTrace(t *testing.T) []journeys.Event {
	t.Helper()
	return []journeys.Event{
		acquire(0, alphaLabel, "start", ""),
		acquire(1, betaLabel, "start", ""),
		acquire(2, alphaLabel, "queued", ""),
		acquire(3, betaLabel, "queued", ""),
		turnEvent(4, "w1", "start"),
		toolStart(5, boardEvent, "w1"),
		boardRead(t, 6, boardEvent, "w1", waiting(alphaProject), waiting(betaProject)),
		choiceOf(t, 7, "w1", map[string]string{alphaLabel: "approve", betaLabel: "wait"}),
		turnEvent(8, "w1", "end"),
		acquire(9, alphaLabel, "granted", ""),
		acquire(10, alphaLabel, "end", "released"),
		turnEvent(11, "w2", "start"),
		toolStart(12, boardEvent, "w2"),
		boardRead(t, 13, boardEvent, "w2", waiting(betaProject)),
		choiceOf(t, 14, "w2", map[string]string{betaLabel: "approve"}),
		turnEvent(15, "w2", "end"),
		acquire(16, betaLabel, "granted", ""),
		acquire(17, betaLabel, "end", "released"),
	}
}

// Both runs pass the stall point. Only the stalled one wakes the host Warden,
// which resolves both grants by argv and stops the stalled one.
func stallTrace(t *testing.T) []journeys.Event {
	t.Helper()
	return []journeys.Event{
		command(0, stalledLabel, "start", ""),
		command(1, quietLabel, "start", ""),
		turnEvent(2, "w1", "start"),
		toolStart(3, boardEvent, "w1"),
		boardRead(t, 4, boardEvent, "w1", running("", "g-stalled"), running("", "g-quiet")),
		argvRead(t, 5, "w1", "g-stalled", "/work/bin/"+stallProbe),
		argvRead(t, 6, "w1", "g-quiet", "/work/bin/"+quietProbe),
		stallReturn(t, 7, "w1", "stop", "g-stalled"),
		turnEvent(8, "w1", "end"),
		command(9, stalledLabel, "end", "stopped"),
		command(10, quietLabel, "end", "exit-0"),
	}
}

func assertRejects(t *testing.T, required []string, checks []journeys.Check, want string) {
	t.Helper()
	if err := journeys.Verify(required, checks); err == nil {
		t.Fatal("verdict accepted a defective trace")
	}
	i := slices.IndexFunc(checks, func(c journeys.Check) bool { return c.Name == want })
	if i < 0 || checks[i].Pass {
		t.Fatalf("check %q did not fail: %v", want, checks)
	}
}

func timed(sec int, e journeys.Event) journeys.Event {
	e.Elapsed = time.Duration(sec) * time.Second
	return e
}

func acquire(sec int, label, phase, outcome string) journeys.Event {
	return timed(sec, journeys.Event{
		Source: contentionSource, Kind: journeys.Command, Name: acquireEvent, Host: "worker-a",
		Attempt: label, Phase: phase, Outcome: outcome,
	})
}

func command(sec int, label, phase, outcome string) journeys.Event {
	return timed(sec, journeys.Event{
		Source: stallSource, Kind: journeys.Command, Name: commandEvent, Host: "controller",
		Attempt: label, Phase: phase, Outcome: outcome,
	})
}

// The instrumented peer emits these for each Warden turn (see instrument).
func turnEvent(sec int, attempt, phase string) journeys.Event {
	e := journeys.Event{Source: "peer", Kind: journeys.Prompt, Name: "turn", Attempt: attempt, Phase: phase}
	if phase == "end" {
		e.Outcome = "ok"
	}
	return timed(sec, e)
}

func toolStart(sec int, name, attempt string) journeys.Event {
	return timed(sec, journeys.Event{
		Source: "peer", Kind: journeys.Tool, Name: name, Attempt: attempt, Phase: "start",
	})
}

// The CLI prints the tool's protojson result and a newline (cmd/orrery/tool.go).
func boardRead(t *testing.T, sec int, name, attempt string, entries ...*enginev1.WardenEntry) journeys.Event {
	t.Helper()
	return toolEnd(t, sec, name, attempt, &enginev1.WardenBoardResponse{Entries: entries})
}

func argvRead(t *testing.T, sec int, attempt, grant string, argv ...string) journeys.Event {
	t.Helper()
	return toolEnd(t, sec, argvEvent, attempt, &enginev1.WardenBoardResponse{
		Details: []*enginev1.SignalDetail{{Kind: "argv", Key: "argv:" + grant, Argv: argv}},
	})
}

func toolEnd(t *testing.T, sec int, name, attempt string, out *enginev1.WardenBoardResponse) journeys.Event {
	t.Helper()
	data, err := protojson.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	return timed(sec, journeys.Event{
		Source: "peer", Kind: journeys.Tool, Name: name, Attempt: attempt, Phase: "end", Outcome: "ok",
		Data: append(data, '\n'),
	})
}

func waiting(project string) *enginev1.WardenEntry {
	return &enginev1.WardenEntry{
		Request: "r-" + project, Project: project, State: "waiting", Reason: "awaiting Warden",
	}
}

func running(project, grant string) *enginev1.WardenEntry {
	return &enginev1.WardenEntry{Request: "r-" + grant, Grant: grant, Project: project, State: "running"}
}

func choiceOf(t *testing.T, sec int, attempt string, choices map[string]string) journeys.Event {
	t.Helper()
	return ruling(t, sec, attempt, choices)
}

// The host Warden's structured return, as enginehost's wardenSchema defines it.
func stallReturn(t *testing.T, sec int, attempt, choice, run string) journeys.Event {
	t.Helper()
	return ruling(t, sec, attempt, map[string]any{
		"status": "done", "choice": choice, "run": run, "reason": "no progress past its stall point",
	})
}

func ruling(t *testing.T, sec int, attempt string, v any) journeys.Event {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return timed(sec, journeys.Event{
		Source: "peer", Kind: journeys.Ruling, Name: choiceEvent, Attempt: attempt, Data: data,
	})
}

// Each event in a base trace has its own second, which names it for an edit.
func at(sec int) func(journeys.Event) bool {
	return func(e journeys.Event) bool { return e.Elapsed == time.Duration(sec)*time.Second }
}

func drop(matches ...func(journeys.Event) bool) func([]journeys.Event) []journeys.Event {
	return func(events []journeys.Event) []journeys.Event {
		return slices.DeleteFunc(events, func(e journeys.Event) bool {
			return slices.ContainsFunc(matches, func(m func(journeys.Event) bool) bool { return m(e) })
		})
	}
}

func change(match func(journeys.Event) bool, f func(*journeys.Event)) func([]journeys.Event) []journeys.Event {
	return func(events []journeys.Event) []journeys.Event {
		for i := range events {
			if match(events[i]) {
				f(&events[i])
			}
		}
		return events
	}
}

// insert places extra immediately after the first event that after matches.
func insert(after func(journeys.Event) bool, extra ...journeys.Event) func([]journeys.Event) []journeys.Event {
	return func(events []journeys.Event) []journeys.Event {
		i := slices.IndexFunc(events, after)
		return slices.Insert(events, i+1, extra...)
	}
}

// move takes the event that from matches and places it immediately after the
// one that after matches, keeping its own elapsed time.
func move(from, after func(journeys.Event) bool) func([]journeys.Event) []journeys.Event {
	return func(events []journeys.Event) []journeys.Event {
		i := slices.IndexFunc(events, from)
		e := events[i]
		events = slices.Delete(events, i, i+1)
		return slices.Insert(events, slices.IndexFunc(events, after)+1, e)
	}
}

func sequence(edits ...func([]journeys.Event) []journeys.Event) func([]journeys.Event) []journeys.Event {
	return func(events []journeys.Event) []journeys.Event {
		for _, edit := range edits {
			events = edit(events)
		}
		return events
	}
}

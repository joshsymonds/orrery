package selection_test

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/selection"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// companions is a line where list/empty is ready at noon and names search/flag, with an hour to wait.
func companions(policy selection.Policy) (*line, *v1.Design, *v1.Design) {
	list, search := agreed("list", "empty"), agreed("search", "flag")
	accept(list, "fixed", "r1", noon(), "empty")
	policy.WaitSeconds = 3600
	l := newLine(policy, list, search)
	l.in.Relations = []selection.Relation{{
		Kind: selection.Companion, Of: ref("list", "empty"), With: ref("search", "flag"), Source: "note-1",
	}}
	return l, list, search
}

// Work waits only for a companion that can still arrive in time and join.
func TestImplausibleCompanion(t *testing.T) {
	for name, spoil := range map[string]func(l *line, search *v1.Design){
		"paused":       func(_ *line, d *v1.Design) { d.Execution = v1.ExecutionIntent_EXECUTION_INTENT_PAUSED },
		"withdrawn":    func(_ *line, d *v1.Design) { d.Execution = v1.ExecutionIntent_EXECUTION_INTENT_WITHDRAWN },
		"unknown":      func(l *line, _ *v1.Design) { l.in.Relations[0].With.Change = "nothing" },
		"acceptance":   func(_ *line, d *v1.Design) { d.Changes[0].Commission.Target = "Accepted" },
		"elsewhere":    func(_ *line, d *v1.Design) { d.Agreements[0].Destinations = []string{"/private/bin/other"} },
		"too late":     func(l *line, _ *v1.Design) { l.in.Relations[0].Expected = noon().Add(2 * time.Hour) },
		"no room":      func(l *line, _ *v1.Design) { l.in.Policies[0].Limit = 1 },
		"past waiting": func(l *line, _ *v1.Design) { l.in.Now = noon().Add(time.Hour) },
		"conflicting": func(l *line, _ *v1.Design) {
			l.in.Relations = append(l.in.Relations, selection.Relation{
				Kind: selection.Conflicts, Of: ref("search", "flag"), With: ref("list", "empty"), Source: "note-2",
			})
		},
		"no wait": func(l *line, _ *v1.Design) {
			l.in.Instructions = []selection.Instruction{{ID: "now", Authority: "message-1", At: noon(), WaitSeconds: new(int64)}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			l, _, search := companions(selection.Policy{})
			spoil(l, search)
			got := l.expect(t, selection.Proceed, "list/fixed")
			if len(got.Companions) != 1 || got.Companions[0].Waiting || got.Companions[0].Why == "" {
				t.Fatalf("not explained: %+v", got.Companions)
			}
		})
	}
}

// The oldest work governs. Younger work waits with it, its named companion gets the last place, and work that has its
// own companion to wait for is not swept into an older batch.
func TestOldestFirst(t *testing.T) {
	l, _, search := companions(selection.Policy{Limit: 2})
	young, busy := agreed("young", "c"), agreed("busy", "c")
	accept(young, "y", "r3", noon().Add(time.Minute), "c")
	l.in.Designs = append([]*v1.Design{young}, l.in.Designs...)
	l.in.Now = noon().Add(2 * time.Minute)
	got := l.expect(t, selection.Waiting)
	if got.Ready[0].Covers[0].Design != "list" || got.Ready[1].Covers[0].Design != "young" {
		t.Fatalf("order %+v", got.Ready)
	}
	accept(search, "flagged", "r2", l.in.Now, "flag")
	batch := l.expect(t, selection.Proceed, "list/fixed", "search/flagged").Batch.ID
	l.finish(t, batch, selection.Released)

	accept(busy, "b", "r4", l.in.Now, "c")
	l.in.Designs = append(l.in.Designs, busy, agreed("later", "c"))
	l.in.Relations = []selection.Relation{{
		Kind: selection.Companion, Of: ref("busy", "c"), With: ref("later", "c"), Source: "note-3",
	}}
	batch = l.expect(t, selection.Proceed, "young/y").Batch.ID
	l.finish(t, batch, selection.Released)
	if got = l.expect(t, selection.Waiting); !got.Wake.Equal(l.in.Now.Add(time.Hour)) {
		t.Fatalf("wake %s", got.Wake)
	}
}

// Required companions ship together or not at all, whatever the deadline, and independent work goes ahead.
func TestRequiredCompanions(t *testing.T) {
	list, search, other := agreed("list", "a", "b"), agreed("search", "c"), agreed("other", "d")
	accept(list, "ka", "ra", noon(), "a")
	accept(search, "kc", "rc", noon().Add(time.Second), "c")
	accept(other, "kd", "rd", noon().Add(2*time.Second), "d")
	l := newLine(selection.Policy{Limit: 2}, list, search, other)
	need := func(of, with selection.ChangeRef) selection.Relation {
		return selection.Relation{
			Kind:   selection.Requires,
			Of:     of,
			With:   with,
			Source: "note",
			Reason: "shared wire format",
		}
	}
	// search needs list/a, which needs list/b, which is not submitted. That also blocks search.
	l.in.Relations = []selection.Relation{
		need(ref("search", "c"), ref("list", "a")),
		need(ref("list", "a"), ref("list", "b")),
	}
	l.in.Now = noon().Add(24 * time.Hour)
	got := l.expect(t, selection.Proceed, "other/kd")
	for _, e := range []selection.Entry{entry(t, got.Ready, "list", "a"), entry(t, got.Ready, "search", "c")} {
		if !slices.Equal(kinds(e), []selection.BlockerKind{selection.BlockedDependency}) || e.Dependencies[0].Met {
			t.Fatalf("dependency hidden: %+v", e)
		}
	}
	l.finish(t, got.Batch.ID, selection.Released)

	// All three must ship together and the limit is two.
	accept(list, "kb", "rb", l.in.Now, "b")
	l.in.Relations = append(l.in.Relations,
		need(ref("list", "b"), ref("list", "a")),
		need(ref("list", "a"), ref("search", "c")),
	)
	if got = l.expect(
		t,
		selection.Blocked,
	); !slices.Contains(
		kinds(entry(t, got.Ready, "search", "c")),
		selection.BlockedLimit,
	) {
		t.Fatalf("limit hidden: %+v", got.Ready)
	}
	// Only an owner's decision raises the limit.
	raise := selection.Instruction{
		ID:    "raise",
		At:    noon(),
		Limit: new(3),
		Scope: selection.Scope{Destination: destination},
	}
	l.in.Instructions = []selection.Instruction{raise}
	l.expect(t, selection.Blocked)
	l.in.Instructions[0].Authority = "message-1"
	got = l.expect(t, selection.Proceed, "list/ka", "search/kc", "list/kb")
	if !slices.Contains(got.Rules, selection.Rule{Name: "limit", Value: "3", Source: "raise"}) {
		t.Fatalf("rules %+v", got.Rules)
	}

	// A requirement found after freezing stops the effect.
	l.in.Relations = append(l.in.Relations, need(ref("list", "b"), ref("other", "new")))
	l.refusal(t, got.Batch.ID, selection.BlockedDependency)
}

func TestConflictingRequirement(t *testing.T) {
	list := agreed("list", "a", "b")
	accept(list, "ka", "ra", noon(), "a")
	accept(list, "kb", "rb", noon(), "b")
	l := newLine(selection.Policy{}, list)
	l.in.Relations = []selection.Relation{
		{Kind: selection.Requires, Of: ref("list", "a"), With: ref("list", "b"), Source: "one"},
		{Kind: selection.Conflicts, Of: ref("list", "a"), With: ref("list", "b"), Source: "two"},
	}
	got := l.expect(t, selection.Proceed, "list/kb")
	if !slices.Contains(kinds(entry(t, got.Ready, "list", "a")), selection.BlockedConflict) {
		t.Fatalf("conflict hidden: %+v", got.Ready)
	}
}

// Settings resolve by scope and then by time. An exception applies only with authority and only to the work it names.
func TestInstructionScope(t *testing.T) {
	list, search := agreed("list", "a"), agreed("search", "c")
	evening := noon().Add(8 * time.Hour)
	accept(list, "ka", "ra", evening, "a")
	accept(search, "kc", "rc", evening.Add(time.Minute), "c")
	l := newLine(selection.Policy{Windows: office()}, list, search)
	l.in.Now = evening.Add(2 * time.Minute)
	urgent := selection.Instruction{
		ID: "urgent", At: evening, IgnoreWindows: true, Scope: selection.Scope{Design: "search"},
	}
	later := selection.Instruction{
		ID: "later", Authority: "message-2", At: evening.Add(time.Minute),
		Windows: []selection.Window{{Start: "22:00", End: "06:00", Zone: "UTC"}},
	}

	probe := func(want selection.Action, wake time.Time, candidates ...string) selection.Decision {
		t.Helper()
		l.saved = nil
		got := l.expect(t, want, candidates...)
		if !got.Wake.Equal(wake) {
			t.Fatalf("wake %s, want %s", got.Wake, wake)
		}
		return got
	}
	morning := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	probe(selection.Scheduled, morning, "list/ka", "search/kc")

	l.in.Instructions = []selection.Instruction{urgent}
	got := probe(selection.Scheduled, morning, "list/ka", "search/kc")
	if !slices.ContainsFunc(
		got.Rules,
		func(r selection.Rule) bool { return r.Source == "urgent" && r.Name == "ignored" },
	) {
		t.Fatalf("an instruction without authority vanished: %+v", got.Rules)
	}
	l.in.Instructions[0].Authority = "message-1"
	probe(selection.Proceed, time.Time{}, "search/kc")

	// The later instruction is wider, so the exception for search stands.
	l.in.Instructions = append(l.in.Instructions, later)
	probe(selection.Proceed, time.Time{}, "search/kc")
	l.in.Instructions = l.in.Instructions[1:]
	probe(selection.Scheduled, time.Date(2026, 12, 23, 22, 0, 0, 0, time.UTC), "list/ka", "search/kc")

	// An expired instruction returns to the policy.
	l.in.Instructions[0].Until = evening.Add(2 * time.Minute)
	probe(selection.Scheduled, morning, "list/ka", "search/kc")
}

// The next opening is when every rule permits the whole batch, not only when the window opens.
func TestOpening(t *testing.T) {
	list := agreed("list", "a")
	friday := time.Date(2026, 12, 25, 18, 0, 0, 0, time.UTC)
	accept(list, "ka", "ra", friday, "a")
	l := newLine(selection.Policy{Windows: office()}, list)
	l.in.Now = friday
	monday := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
	hold := selection.Instruction{ID: "freeze", At: friday, From: monday, Until: monday.Add(24 * time.Hour), Hold: true}
	l.in.Instructions = []selection.Instruction{hold}
	got := l.expect(t, selection.Scheduled, "list/ka")
	if !got.Wake.Equal(monday.Add(24 * time.Hour)) {
		t.Fatalf("opening %s", got.Wake)
	}
	// The grant ends before that opening, so no time alone can help.
	l.in.Grants = []selection.Grant{{
		ID: "g", Design: "list", Destination: destination, At: friday, Expires: monday.Add(time.Hour),
	}}
	if got = l.expect(t, selection.Blocked, "list/ka"); !got.Wake.IsZero() {
		t.Fatalf("hopeless batch wakes at %s", got.Wake)
	}
	l.saved = nil
	if got = l.expect(t, selection.Blocked); !got.Wake.IsZero() {
		t.Fatalf("hopeless work wakes at %s", got.Wake)
	}
}

func TestWindowZones(t *testing.T) {
	// New York springs forward at 02:00 on 8 March 2026.
	windows := []selection.Window{{Days: []string{"sun"}, Start: "04:00", End: "04:00", Zone: "America/New_York"}}
	saturday := time.Date(2026, 3, 7, 12, 0, 0, 0, time.UTC)
	list := agreed("list", "a")
	accept(list, "ka", "ra", saturday, "a")
	l := newLine(selection.Policy{Windows: windows}, list)
	l.in.Now = saturday
	opening := time.Date(2026, 3, 8, 8, 0, 0, 0, time.UTC)
	batch := l.expect(t, selection.Scheduled, "list/ka").Batch.ID
	if r := l.refusal(t, batch, selection.BlockedWindow); !r.Wake.Equal(opening) {
		t.Fatalf("opening %s", r.Wake)
	}
	for at, open := range map[time.Time]bool{
		opening.Add(-time.Second):               false,
		opening:                                 true,
		opening.Add(24*time.Hour - time.Second): true,
		opening.Add(24 * time.Hour):             false,
	} {
		l.in.Now = at
		if r := l.refused(t, selection.Effect{Batch: batch}); (r == nil) != open {
			t.Fatalf("at %s: %v", at, r)
		}
	}
}

// A frozen member that is superseded, or whose Design stops, blocks the batch and never swaps in other work.
func TestFrozenMember(t *testing.T) {
	list := agreed("list", "a")
	accept(list, "ka", "ra", noon(), "a")
	l := newLine(selection.Policy{}, list)
	batch := l.expect(t, selection.Proceed, "list/ka").Batch.ID
	if r := l.refused(t, selection.Effect{Batch: batch}); r != nil {
		t.Fatal(r)
	}
	list.Execution = v1.ExecutionIntent_EXECUTION_INTENT_PAUSED
	l.refusal(t, batch, selection.BlockedExecution)
	list.Execution = v1.ExecutionIntent_EXECUTION_INTENT_WITHDRAWN
	l.refusal(t, batch, selection.BlockedMember)
	list.Execution = v1.ExecutionIntent_EXECUTION_INTENT_ACTIVE
	accept(list, "kb", "rb", noon(), "a")
	l.refusal(t, batch, selection.BlockedMember)
	l.expect(t, selection.Blocked, "list/ka")
	l.finish(t, batch, selection.Dissolved)
	l.expect(t, selection.Proceed, "list/kb")
}

// A receipt already in every member's record ends the batch without a call to Finish.
func TestRecordedRelease(t *testing.T) {
	list := agreed("list", "a", "b")
	accept(list, "ka", "ra", noon(), "a")
	l := newLine(selection.Policy{}, list)
	batch := l.expect(t, selection.Proceed, "list/ka").Batch.ID
	release(list, "ka", noon(), true, destination)
	if r := l.refused(t, selection.Effect{Batch: batch}); r != nil {
		t.Fatalf("reading back a confirmed effect is refused: %v", r)
	}
	l.expect(t, selection.Idle)
	accept(list, "kb", "rb", noon(), "b")
	l.expect(t, selection.Proceed, "list/kb")
}

// First readiness survives the loss of its records and a temporary loss of readiness.
func TestFirstReadiness(t *testing.T) {
	l, list, _ := companions(selection.Policy{})
	l.expect(t, selection.Waiting)
	list.History, list.Observations[0].UnixMillis = nil, 0
	l.in.Now = noon().Add(30 * time.Minute)
	if got := l.expect(t, selection.Waiting); !got.Wake.Equal(noon().Add(time.Hour)) {
		t.Fatalf("wake %s", got.Wake)
	}
	list.Observations[0].ExitCode = new(int32(1))
	l.expect(t, selection.Idle)
	list.Observations[0].ExitCode = new(int32(0))
	l.in.Now = noon().Add(time.Hour)
	if got := l.expect(t, selection.Proceed, "list/fixed"); !got.Batch.Members[0].ReadyAt.Equal(noon()) {
		t.Fatalf("ready at %s", got.Batch.Members[0].ReadyAt)
	}
}

func TestFinishOnce(t *testing.T) {
	list := agreed("list", "a")
	accept(list, "ka", "ra", noon(), "a")
	l := newLine(selection.Policy{}, list)
	batch := l.expect(t, selection.Proceed, "list/ka").Batch.ID
	state := l.load(t).State
	if _, err := selection.Finish(state, batch, "abandoned"); !errors.Is(err, selection.ErrInvalid) {
		t.Fatalf("unknown outcome: %v", err)
	}
	l.finish(t, batch, selection.Released)
	if _, err := selection.Finish(l.load(t).State, batch, selection.Released); !errors.Is(err, selection.ErrBatch) {
		t.Fatalf("second finish: %v", err)
	}
	if err := selection.Validate(l.load(t), selection.Effect{Batch: batch}); !errors.Is(err, selection.ErrBatch) {
		t.Fatalf("effect of a finished batch: %v", err)
	}
	if state.Batch == nil {
		t.Fatal("Finish changed its argument")
	}
}

// Decide changes nothing that it was given, and repeating it with the State it returned repeats the answer.
func TestDecideIsRepeatable(t *testing.T) {
	l, _, _ := companions(selection.Policy{})
	first := l.load(t)
	before, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	_, state, err := selection.Decide(first)
	if err != nil {
		t.Fatal(err)
	}
	after, err := json.Marshal(first)
	if err != nil || string(after) != string(before) {
		t.Fatalf("input changed: %v\n%s\n%s", err, before, after)
	}
	first.State = state
	_, again, err := selection.Decide(first)
	if err != nil {
		t.Fatal(err)
	}
	one, _ := json.Marshal(state)
	two, _ := json.Marshal(again)
	if string(one) != string(two) {
		t.Fatalf("state moved:\n%s\n%s", one, two)
	}
}

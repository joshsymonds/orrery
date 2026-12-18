package suite

import (
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/registry"
)

// The identities of a trace: the recovery request the verifier is asked twice and the attempt it retires.
const (
	blockedRequestID = "recover-5d1f0c2a"
	blockedAttemptID = "attempt-blocked-1"
)

// blockedTrace is the case's own observations when the product did what is wanted: the recovery held while the first
// daemon runs, replayed after a restart and answered cancel, one handoff, one recovery, then the publication.
func blockedTrace(t *testing.T) []journeys.Event {
	t.Helper()
	return []journeys.Event{
		blockedDaemon("start"), blockedDaemon("ready"),
		blockedRuled(t, blockedHeld, blockedRuling{Request: blockedRequestID, Attempt: blockedAttemptID}),
		blockedDaemon("exit"), blockedDaemon("start"), blockedDaemon("ready"),
		blockedRuled(t, blockedCancel, blockedRuling{Request: blockedRequestID, Attempt: blockedAttemptID}),
		blockedPlanner(blockedHandoff, blockedAttemptID),
		blockedPlanner(blockedRecovery, blockedAttemptID),
		{Source: "observer", Kind: journeys.Proof, Name: "publication", Outcome: "ok"},
	}
}

func blockedDaemon(phase string) journeys.Event {
	return journeys.Event{Source: "fixture", Kind: journeys.Process, Name: blockedDaemonName, Phase: phase}
}

func blockedRuled(t *testing.T, outcome string, r blockedRuling) journeys.Event {
	t.Helper()
	return journeys.Event{
		Source: blockedSource, Kind: journeys.Ruling, Name: blockedJudgment, Phase: "end", Role: "verifier",
		Outcome: outcome, Data: routeJSON(t, r),
	}
}

// blockedPlanner is a planner event that succeeded and names the proof attempt.
func blockedPlanner(name, attempt string) journeys.Event {
	return journeys.Event{
		Source: blockedSource, Kind: journeys.Protocol, Name: name, Phase: "end", Role: "planner", Outcome: "ok",
		Data: []byte(attempt),
	}
}

func TestBlockedproofVerdictAcceptsTheWantedTrace(t *testing.T) {
	t.Parallel()
	if err := journeys.Verify(blockedproofRequired(), blockedproofChecks(blockedTrace(t))); err != nil {
		t.Fatal(err)
	}
}

// A delivery that never blocked, as the standard participants give, publishes and still fails every check: the case
// cannot pass on the successful delivery alone.
func TestBlockedproofVerdictRejectsADeliveryThatNeverBlocked(t *testing.T) {
	t.Parallel()
	unblocked := slices.DeleteFunc(blockedTrace(t), func(e journeys.Event) bool {
		return e.Source == blockedSource
	})
	checks := blockedproofChecks(unblocked)
	if len(checks) != len(blockedproofRequired()) {
		t.Fatalf("%d checks, want %d", len(checks), len(blockedproofRequired()))
	}
	for _, c := range checks {
		if c.Pass || !slices.Contains(blockedproofRequired(), c.Name) {
			t.Errorf("check %q pass=%v, want a declared check that fails", c.Name, c.Pass)
		}
	}
}

// Each fault is one thing the product could get wrong. It must fail its own check and leave the others passing, so a
// failure names what went wrong: a recovery never held, never replayed by a restart or not answered by cancel, a second
// or misdirected handoff, and a recovery that failed, came late or blocked again.
func TestBlockedproofVerdictRejectsEachFault(t *testing.T) {
	t.Parallel()
	type edit func(*testing.T, []journeys.Event) []journeys.Event
	judgment := func(n int) func(journeys.Event) bool {
		return func(e journeys.Event) bool {
			if e.Name != blockedJudgment {
				return false
			}
			n--
			return n < 0
		}
	}
	named := func(name string) func(journeys.Event) bool {
		return func(e journeys.Event) bool { return e.Name == name }
	}
	daemon := func(phase string, n int) func(journeys.Event) bool {
		return func(e journeys.Event) bool {
			if e.Name != blockedDaemonName || e.Phase != phase {
				return false
			}
			n--
			return n < 0
		}
	}
	// A matcher counts as it scans, so every edit makes a fresh one from its factory.
	type match = func() func(journeys.Event) bool
	judged := func(n int) match { return func() func(journeys.Event) bool { return judgment(n) } }
	daemonAt := func(phase string, n int) match {
		return func() func(journeys.Event) bool { return daemon(phase, n) }
	}
	is := func(name string) match { return func() func(journeys.Event) bool { return named(name) } }
	rule := func(n int, outcome string, r blockedRuling) edit {
		return func(t *testing.T, ev []journeys.Event) []journeys.Event {
			t.Helper()
			ev[partitionAt(t, ev, judgment(n))] = blockedRuled(t, outcome, r)
			return ev
		}
	}
	// move puts the event from matches just before the event before matches.
	move := func(from, before match) edit {
		return func(t *testing.T, ev []journeys.Event) []journeys.Event {
			t.Helper()
			return partitionMove(ev, partitionAt(t, ev, from()), partitionAt(t, ev, before()))
		}
	}
	// drop deletes n events from the one m matches.
	drop := func(m match, n int) edit {
		return func(t *testing.T, ev []journeys.Event) []journeys.Event {
			t.Helper()
			i := partitionAt(t, ev, m())
			return slices.Delete(ev, i, i+n)
		}
	}
	// after inserts the event e makes just after the one m matches, or a copy of that event when e is nil.
	after := func(m match, e func(*testing.T) journeys.Event) edit {
		return func(t *testing.T, ev []journeys.Event) []journeys.Event {
			t.Helper()
			i := partitionAt(t, ev, m())
			inserted := ev[i]
			if e != nil {
				inserted = e(t)
			}
			return slices.Insert(ev, i+1, inserted)
		}
	}
	set := func(m match, f func(*journeys.Event)) edit {
		return func(t *testing.T, ev []journeys.Event) []journeys.Event {
			t.Helper()
			f(&ev[partitionAt(t, ev, m())])
			return ev
		}
	}
	other := blockedRuling{Request: "recover-other", Attempt: "attempt-other"}
	wanted := blockedRuling{Request: blockedRequestID, Attempt: blockedAttemptID}
	again := func(t *testing.T) journeys.Event { t.Helper(); return blockedRuled(t, blockedCancel, other) }
	faults := []struct {
		name, check string
		apply       edit
	}{
		{"first judgment answered", blockedCheck, rule(0, blockedCancel, wanted)},
		{"first judgment names no attempt", blockedCheck,
			rule(0, blockedHeld, blockedRuling{Request: blockedRequestID})},
		{"held after the daemon exit", blockedCheck, move(judged(0), daemonAt("start", 1))},
		{"held before the daemon was ready", blockedCheck, move(judged(0), daemonAt("ready", 0))},
		{"never restarted", blockedReplayedCheck, drop(daemonAt("exit", 0), 3)},
		{"replayed before the daemon was ready", blockedReplayedCheck, move(judged(1), daemonAt("ready", 1))},
		{"another request judged after the restart", blockedReplayedCheck, rule(1, blockedCancel, other)},
		{"replay answered resume", blockedReplayedCheck, rule(1, "resume", wanted)},
		{"request judged a third time", blockedReplayedCheck, after(judged(1), nil)},
		{"no handoff", blockedHandoffCheck, drop(is(blockedHandoff), 1)},
		{"handed off twice", blockedHandoffCheck, after(is(blockedHandoff), nil)},
		{"handed off before the replay", blockedHandoffCheck, move(is(blockedHandoff), judged(1))},
		{"handed off after the recovery", blockedHandoffCheck, move(is(blockedHandoff), is("publication"))},
		{"handoff of another attempt", blockedHandoffCheck,
			set(is(blockedHandoff), func(e *journeys.Event) { e.Data = []byte(other.Attempt) })},
		{"recovery failed", blockedRecoveredCheck,
			set(is(blockedRecovery), func(e *journeys.Event) { e.Outcome = "failed" })},
		{"no recovery", blockedRecoveredCheck, drop(is(blockedRecovery), 1)},
		{"recovered twice", blockedRecoveredCheck, after(is(blockedRecovery), nil)},
		{"published before the recovery", blockedRecoveredCheck, move(is("publication"), is(blockedRecovery))},
		{"blocked again after the recovery", blockedRecoveredCheck, after(is(blockedRecovery), again)},
	}
	for _, f := range faults {
		t.Run(f.name, func(t *testing.T) {
			t.Parallel()
			partitionOnlyFails(t, blockedproofRequired(), blockedproofChecks(f.apply(t, blockedTrace(t))), f.check)
		})
	}
}

// The case runs in the repair and recovery packs, never as a smoke case, and keeps every delivery assertion beside its
// own and the stale inspection its replaced attempt makes possible (R7).
func TestBlockedproofCaseRunsInTheRepairAndRecoveryGroups(t *testing.T) {
	t.Parallel()
	want := slices.Concat(newDelivery().scenario().Required, blockedproofRequired(), []string{inspectionStaleCheck})
	for _, pack := range []string{"repair", "recovery"} {
		got, err := registry.Pack([]journeys.Scenario{blockedproofCase()}, pack)
		if err != nil || len(got) != 1 {
			t.Fatalf("%s pack = %d cases, %v; want 1", pack, len(got), err)
		}
		sc := got[0]
		if sc.Name != blockedName || sc.Smoke || !sc.Sad || !slices.Equal(sc.Groups, []string{"repair", "recovery"}) ||
			!slices.Equal(sc.Required, want) || sc.Setup == nil || sc.Actor == nil || sc.Verdict == nil ||
			sc.Cleanup == nil {
			t.Errorf("case = %s smoke=%v sad=%v %v %v, want %s in repair and recovery with %v", sc.Name, sc.Smoke,
				sc.Sad, sc.Groups, sc.Required, blockedName, want)
		}
	}
}

// The replan replaces the blocked attempt, so the case's live inspection must answer the replaced receiver
// unavailable, with no project data, beside the current comparisons. Without it the case fails only the stale check;
// a stale receiver given project data or called available fails it beside the current check.
func TestBlockedproofCaseRequiresAStaleInspection(t *testing.T) {
	t.Parallel()
	required := append(inspectionRequired(), inspectionStaleCheck)
	both := []string{inspectionCurrentCheck, inspectionStaleCheck}
	for _, c := range []struct {
		name  string
		fails []string
		edits []fleetEdit
	}{
		{"a stale receiver beside the current one", nil, inspectionAnswers(inspectionBeside(t, inspectionPast()))},
		{"superseded task at the same candidate", nil, inspectionAnswers(inspectionBeside(t, inspectionSuperseded()))},
		{"no stale entry", []string{inspectionStaleCheck}, nil},
		{"stale receiver served project data", both, inspectionAnswers(inspectionServed(t))},
		{"stale receiver answered available", both, inspectionAnswers(inspectionAvailable(t))},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			events := slices.Concat(inspectionEdited(t, c.edits...), blockedTrace(t))
			checks := slices.DeleteFunc(blockedproofCase().Verdict(events), func(k journeys.Check) bool {
				return !slices.Contains(required, k.Name)
			})
			inspectionFails(t, required, checks, c.fails)
		})
	}
}

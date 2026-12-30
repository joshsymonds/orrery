package rollout_test

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/vada/internal/delivery/rollout"
)

// guardedSwitch is a watched switch that its host may put back by itself.
func (w *world) guardedSwitch(changes ...rollout.Change) rollout.Transition {
	one := w.transition("switch", changes...)
	compatible := probe("storage")
	one.Probes = []rollout.Probe{probe("sessions")}
	one.Recovery = &rollout.Recovery{
		WithinSeconds: 300, Health: probe("answers"), Compatible: &compatible,
		Restore: &rollout.Call{Binding: rollout.Binding{
			ID: "switch-back", Command: []string{"back"}, Enforces: true,
			Writes: []rollout.Reach{{Kind: "service", ID: "*", Action: rollout.RestoreAction}},
		}},
	}
	return one
}

// A restoration holds back what it concerns. What repairs its cause elsewhere goes on, even while its probe fails.
func TestLedgerRestorationHoldsBackWhatItConcerns(t *testing.T) {
	w := newWorld(t)
	w.healthy["save"] = "broken"
	deploy := w.transition("deploy", service("api"))
	deploy.Probes, deploy.RetrySeconds = []rollout.Probe{probe("save")}, 0
	rest := w.transition("rest", service("rest"))
	rest.After = []string{"deploy"}
	w.propose(deploy)
	w.propose(rest)
	w.advance()
	back := w.transition("back", change("service", "api", rollout.RestoreAction, "v2", "v1"))
	back.Restores, back.Probes, back.RetrySeconds = "deploy", []rollout.Probe{probe("save")}, 0
	w.permit = func(q rollout.Authority) (rollout.Permit, error) {
		if q.Restoring {
			return rollout.Permit{}, &rollout.RefusalError{Reason: "nobody has permitted that"}
		}
		return everything(q), nil
	}
	w.propose(back)
	w.healthy["save"] = "good"
	w.mustDecide("deploy", rollout.Decision{ID: "looked", Verify: true})
	w.advance()
	w.done("deploy")
	w.waits("rest", "waits for the restoration back")

	w.permit, w.healthy["save"] = nil, "broken"
	repair := w.transition("repair", change("database", "main", "repair", "damaged", "sound"))
	w.apply["repair"] = func() int32 { w.held["database:main"], w.healthy["save"] = "sound", "good"; return 0 }
	w.propose(repair)
	w.advance()
	w.stopped("back", rollout.Failed, "probe save")
	w.done("repair")
	w.mustDecide("back", rollout.Decision{ID: "repaired", Verify: true})
	w.advance()
	w.done("back")
	w.wrote("deploy", "back", "repair")
}

// The pause between looks holds for a Release that may not go on, too.
func TestLedgerReadBackKeepsThePause(t *testing.T) {
	w := newWorld(t)
	w.apply["push"] = func() int32 { return 0 }
	w.propose(w.transition("push", service("api")))
	w.advance()
	w.waits("push", "waits for service:api")
	looked, version := len(w.limits), w.ledger().Version
	if _, err := w.dispatcher().ReadBack(t.Context(), w.ledger()); err != nil {
		t.Fatal(err)
	}
	if len(w.limits) != looked || w.ledger().Version != version {
		t.Fatal("a look that was not due was made and recorded")
	}
	w.held["service:api"] = "v2"
	w.pass(time.Minute)
	if _, err := w.dispatcher().ReadBack(t.Context(), w.ledger()); err != nil {
		t.Fatal(err)
	}
	w.done("push")
}

// Each stop is answered by itself. An earlier answer repeats no later command, whose host may still act.
func TestLedgerRepeatsOnlyWhatWasAnswered(t *testing.T) {
	w := newWorld(t)
	one := w.guardedSwitch(service("controller"))
	one.Apply.Binding.Repeatable = true
	w.apply["switch"] = func() int32 { return 1 }
	w.propose(one)
	w.advance()
	w.stopped("switch", rollout.Failed, "exited with 1")
	w.mustDecide("switch", rollout.Decision{ID: "first"})
	w.away = errors.New("connection lost")
	w.advance()
	w.waits("switch", "own recovery cannot be ended")
	w.pass(2 * time.Minute)
	w.away = nil
	w.advance()
	w.stopped("switch", rollout.Failed, "exited with 1")
	w.wrote("switch", "switch")
	w.apply["switch"] = nil
	w.mustDecide("switch", rollout.Decision{ID: "second"})
	w.advance()
	w.done("switch")
	w.wrote("switch", "switch", "switch")
}

// A verdict stands only once the host can no longer act on its own one.
func TestLedgerConcludesAfterTheWatchEnded(t *testing.T) {
	for name, tc := range map[string]struct {
		held, answer string
		outcome      rollout.Outcome
	}{
		"healthy":      {"v2", "good", rollout.Healthy},
		"contradicted": {"v9", "good", rollout.Failed},
		"failed":       {"v2", "broken", rollout.Failed},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			one := w.guardedSwitch(service("controller"))
			one.RetrySeconds = 0
			w.propose(one)
			w.healthy["sessions"], w.away = tc.answer, errors.New("connection lost")
			w.looking = func() {
				// The third look is the probe, after the reads before and after the write.
				if len(w.limits) == 4 {
					w.held["service:controller"] = tc.held
				}
			}
			l := w.advance()
			w.waits("switch", "own recovery cannot be ended")
			if p := l.Find("switch"); p.Done() || len(p.Verifications) != 1 || !l.Uncertain() || len(w.claims) != 1 {
				t.Fatalf("the verdict stands while the host can act: %s, claims %v", show(p), w.claims)
			}
			// Its deadline passes while the host is away.
			w.pass(time.Hour)
			w.away = nil
			l = w.advance()
			p := l.Find("switch")
			if p.Health() != tc.outcome || len(p.Verifications) != 1 || len(w.claims) != 0 {
				t.Fatalf("%s, claims %v, want one verification that is %s", show(p), w.claims, tc.outcome)
			}
		})
	}
}

// A replacement never works beside a host that can still put the earlier state back.
func TestLedgerReplacementEndsTheWatch(t *testing.T) {
	w := newWorld(t)
	w.apply["switch"] = func() int32 { w.held["service:web"] = "v2"; return 0 }
	w.propose(w.guardedSwitch(service("api"), service("web")))
	w.advance()
	w.waits("switch", "waits for service:api")
	next := w.transition("next", service("api"))
	next.Replaces = []string{"switch"}
	w.away = errors.New("connection lost")
	w.refuses(next, "its host may still restore by itself")
	w.away, w.recovered = nil, &rollout.Recovered{Outcome: rollout.NotApplied, Detail: "restored"}
	w.refuses(next, "acted by itself first")
	w.recovered = nil
	w.propose(next)
	w.advance()
	w.done("next")
}

// Two records of one Release identity never share an operation.
func TestLedgerSeriesKeepsOperationsApart(t *testing.T) {
	w := newWorld(t)
	seen := map[string]bool{}
	for _, series := range []string{"", "first", "second"} {
		l, err := w.dispatcher().
			Propose(t.Context(), rollout.Ledger{Release: "batch", Series: series, Version: w.ledger().Version},
				w.transition("canary", service("one")))
		if err != nil {
			t.Fatal(err)
		}
		seen[l.Find("canary").Operation] = true
	}
	if len(seen) != 3 {
		t.Fatalf("operations are shared: %v", seen)
	}
}

// An effect that a command always has can be in place already. It is planned, read and confirmed without a change.
func TestLedgerPlansAnEffectThatIsInPlace(t *testing.T) {
	w := newWorld(t)
	kept := change("service", "api", "deploy", "A", "A")
	w.refuses(w.transition("nothing", kept), "would change nothing")
	w.propose(w.transition("workflow", kept, change("service", "web", "deploy", "B1", "B2")))
	w.advance()
	p := w.done("workflow")
	if p.Receipts[0].Changed || !p.Receipts[1].Changed {
		t.Fatalf("receipts are %s", show(p.Receipts))
	}
	drifted := w.transition(
		"again",
		change("service", "api", "deploy", "A", "A"),
		change("service", "web", "deploy", "B2", "B3"),
	)
	w.held["service:api"] = "X"
	w.propose(drifted)
	w.advance()
	w.stopped("again", rollout.Failed, `holds "X", not the expected "A"`)
	w.wrote("workflow")
}

// A half-done switch can be taken back by a command that always restores both parts.
func TestLedgerRestoresAPartialSwitch(t *testing.T) {
	w := newWorld(t)
	w.apply["canary"] = func() int32 { w.held["profile:one"] = "v2"; return 0 }
	canary := w.transition(
		"canary",
		change("profile", "one", "switch", "v1", "v2"),
		change("process", "one", "switch", "p1", "p2"),
	)
	canary.RetrySeconds = 0
	w.propose(canary)
	w.advance()
	w.stopped("canary", rollout.Failed, "process:one")
	back := func(process string) rollout.Transition {
		out := w.transition("back", change("profile", "one", rollout.RestoreAction, "v2", "v1"),
			change("process", "one", rollout.RestoreAction, process, "p1"))
		out.Restores = "canary"
		return out
	}
	w.refuses(back("p2"), "as both the expected and the desired one")
	w.propose(back("p1"))
	w.advance()
	w.done("back")
	w.wrote("canary", "back")
	if l := w.ledger(); !l.Undone(l.Find("canary")) {
		t.Fatalf("the switch still stands: %s", show(l))
	}
}

// One command can take over from several that stopped.
func TestLedgerReplacesSeveral(t *testing.T) {
	w := newWorld(t)
	for _, id := range []string{"api", "web"} {
		w.apply[id] = func() int32 { return 1 }
		w.propose(w.transition(id, service(id)))
	}
	rest := w.transition("rest", service("rest"))
	rest.After = []string{"api", "web"}
	w.propose(rest)
	w.advance()
	both := w.transition("both", service("api"), service("web"))
	both.Replaces = []string{"api"}
	w.refuses(both, "web has not settled service:web")
	both.Replaces = []string{"api", "web"}
	w.propose(both)
	w.advance()
	w.done("rest")
	w.wrote("api", "web", "both", "rest")
}

// The look at a predecessor before a dispatch is repeated like any other of its probe, and within the same time.
func TestLedgerLooksAgainAtAPredecessor(t *testing.T) {
	for name, tc := range map[string]struct {
		pass time.Duration
		well bool
	}{"it recovers": {time.Minute, true}, "it does not": {11 * time.Minute, false}} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			canary := w.transition("canary", service("one"))
			canary.Probes = []rollout.Probe{probe("remote")}
			rest := w.transition("rest", service("two"))
			rest.After = []string{"first", "canary"}
			w.propose(w.transition("first", service("zero")))
			w.propose(canary)
			w.propose(rest)
			w.unread["service:two"] = true
			w.advance()
			w.done("canary")
			w.unread["service:two"], w.healthy["remote"] = false, "broken"
			w.pass(2 * time.Minute)
			w.advance()
			w.waits("rest", "canary is not healthy now")
			w.wrote("first", "canary")
			if tc.well {
				w.healthy["remote"] = "good"
			}
			w.pass(tc.pass)
			w.advance()
			if tc.well {
				w.done("rest")
				w.wrote("first", "canary", "rest")
				return
			}
			w.stopped("rest", rollout.Failed, "canary is no longer healthy")
			w.wrote("first", "canary")
		})
	}
}

// All looks of a verification share its deadline, whatever each of them takes.
func TestLedgerBoundsAWholeVerification(t *testing.T) {
	w := newWorld(t)
	one := w.transition("deploy", service("api"))
	one.Probes = []rollout.Probe{probe("first"), probe("second"), probe("third")}
	w.propose(one)
	w.looking = func() {
		if len(w.limits) > 3 {
			w.pass(w.limits[len(w.limits)-1])
		}
	}
	start := w.clock.Now()
	w.advance()
	if took := w.clock.Now().Sub(start); took > 10*time.Minute {
		t.Fatalf("the verification took %s of its 10 minutes", took)
	}
	w.stopped("deploy", rollout.Unknown, "no time was left")
}

// A host puts back what its restoring command covers. What stays keeps its receipt.
func TestLedgerRecoveryRestoresAPart(t *testing.T) {
	w := newWorld(t)
	migration := change("database", "main", "migrate", "7", "8")
	migration.Indirect = true
	one := w.guardedSwitch(service("api"), migration)
	narrow := one
	recovery := *one.Recovery
	recovery.Restore = &rollout.Call{Binding: rollout.Binding{
		ID: "elsewhere", Command: []string{"back"}, Enforces: true,
		Writes: []rollout.Reach{{Kind: "queue", ID: "*", Action: rollout.RestoreAction}},
	}}
	narrow.Recovery = &recovery
	w.refuses(narrow, "not approved to restore any resource")
	w.propose(one)
	w.crashes("before the receipt")
	if s := w.starts[0]; !s.Restore {
		t.Fatalf("the host was given %s", show(s))
	}
	w.held["service:api"] = "v1"
	w.recovered = &rollout.Recovered{Outcome: rollout.NotApplied, Detail: "restored"}
	w.advance()
	p := w.stopped("switch", rollout.Failed, "restored")
	if len(p.Receipts) != 1 || p.Receipts[0].Resource.Key() != "database:main" || len(w.claims) != 0 {
		t.Fatalf("receipts %s, claims %v", show(p.Receipts), w.claims)
	}
}

// A failure is answered by a change that was examined, and by nothing less.
func TestLedgerFailureOutlivesAWeakerCheck(t *testing.T) {
	w := newWorld(t)
	w.healthy["save"] = "broken"
	deploy := w.transition("deploy", service("api"))
	deploy.Probes, deploy.RetrySeconds = []rollout.Probe{probe("save")}, 0
	w.propose(deploy)
	w.advance()
	seen := w.transition("seen", change("service", "api", "observe", "", "v2"))
	seen.Apply = nil
	w.propose(seen)
	l := w.advance()
	w.done("seen")
	if l.Corrected(l.Find("deploy")) || l.Health() != rollout.Failed {
		t.Fatalf("a look without a probe erased the failure: %s", show(l))
	}
	w.propose(w.transition("blind", change("service", "api", "deploy", "v2", "v3")))
	if l = w.advance(); l.Corrected(l.Find("deploy")) {
		t.Fatal("a change that nobody examined answers a failed probe")
	}
	examined := w.transition("examined", change("service", "api", "observe", "", "v3"))
	examined.Apply, examined.Probes, w.healthy["save"] = nil, deploy.Probes, "good"
	w.propose(examined)
	if l = w.advance(); !l.Corrected(l.Find("deploy")) || l.Health() != rollout.Healthy {
		t.Fatalf("the examined change does not count: %s", show(l))
	}
}

// The last receipt does not hide that another resource has changed since its own.
func TestLedgerNoticesAChangeBetweenLooks(t *testing.T) {
	w := newWorld(t)
	w.apply["deploy"] = func() int32 { w.held["service:api"] = "v2"; return 0 }
	w.propose(w.transition("deploy", service("api"), service("web")))
	w.advance()
	w.waits("deploy", "waits for service:web")
	w.held["service:api"], w.held["service:web"] = "v9", "v2"
	w.pass(time.Minute)
	l := w.advance()
	p := w.stopped("deploy", rollout.Failed, `service:api now holds "v9"`)
	if len(p.Receipts) != 2 || l.Health() != rollout.Failed || !slices.Equal(p.Choices(), []string{"verify"}) {
		t.Fatalf("the record is %s", show(p))
	}
	w.held["service:api"] = "v2"
	w.mustDecide("deploy", rollout.Decision{ID: "back", Verify: true})
	w.advance()
	w.done("deploy")
	w.wrote("deploy")
}

func TestLedgerRefusesTwoAnswersInOne(t *testing.T) {
	w := newWorld(t)
	one := w.transition("deploy", service("api"))
	one.Probes = []rollout.Probe{probe("save")}
	w.propose(one)
	w.advance()
	err := w.decide("deploy", rollout.Decision{ID: "both", Verify: true, Settled: "observation"})
	if err == nil || !strings.Contains(err.Error(), "not both") {
		t.Fatalf("Decide = %v", err)
	}
}

// An operation that expires after a part was written says what is there.
func TestLedgerExpiryNamesWhatWasWritten(t *testing.T) {
	w := newWorld(t)
	one := w.transition("deploy", service("api"), service("web"))
	one.Apply.Binding.Repeatable, one.Expires = true, w.clock.Now().Add(time.Hour)
	w.apply["deploy"] = func() int32 { w.held["service:api"] = "v2"; return 1 }
	w.propose(one)
	w.advance()
	w.permit = func(rollout.Authority) (rollout.Permit, error) {
		return rollout.Permit{}, &rollout.RefusalError{Reason: "held"}
	}
	w.mustDecide("deploy", rollout.Decision{ID: "again"})
	w.advance()
	w.waits("deploy", "held")
	w.pass(2 * time.Hour)
	w.advance()
	p := w.stopped("deploy", rollout.Failed, "Confirmed before: service:api")
	if strings.Contains(p.Stop.Reason, "nothing was written") || !p.Stop.Expired {
		t.Fatalf("the stop is %s", show(p.Stop))
	}
}

// However much was written since, putting back what a transition replaced is not a forward change.
func TestLedgerPutsNothingOlderBack(t *testing.T) {
	w := newWorld(t)
	for _, step := range []rollout.Transition{
		w.transition("a", change("service", "api", "deploy", "v1", "v2")),
		w.transition("b", change("service", "api", "deploy", "v2", "v3")),
	} {
		w.propose(step)
		w.advance()
	}
	w.refuses(w.transition("c", change("service", "api", "deploy", "v3", "v1")), "put back what a replaced")
	back := w.transition("back", change("service", "api", rollout.RestoreAction, "v3", "v2"))
	back.Restores = "b"
	w.propose(back)
	w.advance()
	// What was taken back can be published again.
	w.propose(w.transition("again", change("service", "api", "deploy", "v2", "v3")))
	w.advance()
	w.done("again")
}

// The instructions that permitted a command are on record before it can start.
func TestLedgerKeepsTheGrantsOfALostDispatch(t *testing.T) {
	for _, at := range []string{"before the dispatch", "after the write"} {
		w := newWorld(t)
		w.propose(w.transition("deploy", service("api")))
		w.crashes(at)
		l := w.ledger()
		if got := l.Find("deploy").Attempts[0].Grants; !slices.Equal(got, []string{"owner/go"}) {
			t.Fatalf("a controller that died %s left the grants %v", at, got)
		}
	}
}

// The host restored, somebody repaired the cause, and the offered retry runs the command again.
func TestLedgerRetriesAfterTheHostRestored(t *testing.T) {
	w := newWorld(t)
	one := w.guardedSwitch(service("controller"))
	one.Apply.Binding.Repeatable = true
	w.propose(one)
	w.crashes("before the receipt")
	w.held["service:controller"] = "v1"
	w.recovered = &rollout.Recovered{Outcome: rollout.NotApplied, Detail: "restored"}
	w.advance()
	if p := w.stopped("switch", rollout.Failed, "restored"); !slices.Contains(p.Choices(), "retry") {
		t.Fatalf("choices are %v", p.Choices())
	}
	w.mustDecide("switch", rollout.Decision{ID: "again"})
	w.recovered = nil
	// The record of the first command still says what its host did.
	first := w.ledger().Transitions[0].Attempts[0].Execution
	ended := w.runs[first]
	ended.Recovered = &rollout.Recovered{Outcome: rollout.NotApplied, Detail: "restored"}
	w.runs[first], w.keeps = ended, true
	w.advance()
	w.done("switch")
	w.wrote("switch", "switch")
}

// A command that its host cannot start is not tried for ever, and somebody is told.
func TestLedgerStopsAfterFailedStarts(t *testing.T) {
	w := newWorld(t)
	one := w.transition("deploy", service("api"))
	w.propose(one)
	w.unstarted = "its environment could not be prepared"
	tries := func() int { return len(w.ledger().Transitions[0].Attempts) }
	for range 2 {
		w.advance()
		w.waits("deploy", w.unstarted)
		w.pass(time.Minute)
	}
	w.advance()
	w.stopped("deploy", rollout.Failed, "could not be started 3 times")
	w.pass(time.Hour)
	w.advance()
	if tries() != 3 || len(w.claims) != 0 {
		t.Fatalf("%d tries, claims %v", tries(), w.claims)
	}
	w.unstarted = ""
	w.mustDecide("deploy", rollout.Decision{ID: "repaired"})
	w.advance()
	w.done("deploy")
}

// A published pin endangers a host of the audience for which nothing has been planned yet.
func TestLedgerExposesWhatNobodyPlanned(t *testing.T) {
	w := newWorld(t)
	pin := w.transition("pin", change("pin", "fleet", "publish", "a", "b"))
	pin.Apply.Binding.Writes[0].Exposes = []rollout.Exposure{
		{Resource: "service:main", How: "a normal switch"}, {Resource: "service:other", How: "a normal switch"},
	}
	w.propose(pin)
	l := w.advance()
	w.done("pin")
	if got := l.Exposures(); len(got) != 0 {
		t.Fatalf("a complete Release exposes %v", got)
	}
	got := l.Exposures("service:main")["pin:fleet"]
	if len(got) != 1 || got[0].Resource != "service:main" {
		t.Fatalf("exposures are %v, want the owed host alone", got)
	}
}

// A synchronous command can say that something it started may go on. Its resource then stays taken.
func TestLedgerKeepsTheClaimOfAnUnsettledCommand(t *testing.T) {
	w := newWorld(t)
	one := w.transition("switch", service("canary"))
	one.RetrySeconds = 0
	w.apply["switch"] = func() int32 { return rollout.Unsettled }
	w.propose(one)
	w.advance()
	p := w.stopped("switch", rollout.Unknown, "could not learn its own result")
	if !slices.Contains(p.Choices(), "settle") || slices.Contains(p.Choices(), "replace") || len(w.claims) != 1 {
		t.Fatalf("choices %v, claims %v", p.Choices(), w.claims)
	}
	next := w.transition("next", service("canary"))
	next.Replaces = []string{"switch"}
	w.refuses(next, "settle it first")
}

func TestLedgerRestorationStartsDuringVerification(t *testing.T) {
	w := newWorld(t)
	w.keeps = true // The original receipt predates the host's recovery.
	w.recovered = &rollout.Recovered{
		Outcome: rollout.RestorationPending,
		Detail:  "restoration supervisor still working",
	}
	w.propose(w.guardedSwitch(service("api")))
	w.advance()
	p := w.stopped("switch", rollout.Unknown, "supervisor")
	if len(w.claims) != 1 || !p.Unsettled() || !slices.Equal(p.Choices(), []string{"settle"}) {
		t.Fatalf("late restoration lost its claim: %s", show(p))
	}
	w.mustDecide("switch", rollout.Decision{ID: "ended", Settled: "supervisor-ended"})
	if len(w.claims) != 0 {
		t.Fatal("settled restoration still claimed")
	}
}

func TestLedgerWaitsForRestorationSupervisor(t *testing.T) {
	w := newWorld(t)
	one := w.transition("switch", service("canary"))
	one.Probes = []rollout.Probe{probe("sessions")}
	one.Recovery = &rollout.Recovery{WithinSeconds: 300, Health: probe("answers")}
	w.recovered = &rollout.Recovered{
		Outcome: rollout.RestorationPending,
		Detail:  "restoration supervisor still working",
	}
	w.apply["switch"] = func() int32 { w.reach(one); return 0 }
	w.propose(one)
	w.advance()
	p := w.stopped("switch", rollout.Unknown, "supervisor")
	if len(w.claims) != 1 || len(p.Receipts) != 0 {
		t.Fatal("transient identity settled a live writer")
	}
	w.mustDecide("switch", rollout.Decision{ID: "ended", Settled: "supervisor-ended"})
	l := w.ledger()
	if len(w.claims) != 0 || l.Find("switch").Unsettled() {
		t.Fatal("settled restoration still claimed")
	}
}

func TestLedgerWaitsForSupervisorEvenAtDesiredIdentity(t *testing.T) {
	w := newWorld(t)
	one := w.transition("switch", service("canary"))
	one.Probes = []rollout.Probe{probe("sessions")}
	one.Recovery = &rollout.Recovery{WithinSeconds: 300, Health: probe("answers")}
	w.recovered = &rollout.Recovered{Outcome: rollout.Unknown, Detail: "no answer"}
	w.apply["switch"] = func() int32 { w.reach(one); return rollout.Unsettled }
	w.propose(one)
	w.advance()
	p := w.stopped("switch", rollout.Unknown, "supervisor")
	if len(w.claims) != 1 || len(p.Receipts) != 0 {
		t.Fatal("transient identity settled a live writer")
	}
	w.mustDecide("switch", rollout.Decision{ID: "ended", Settled: "supervisor-ended"})
	l := w.ledger()
	if len(w.claims) != 0 || !l.Find("switch").Confirmed() {
		t.Fatal("settled effect not recognized")
	}
}

func TestLedgerFinalReadAfterSupervisor(t *testing.T) {
	for _, name := range []string{"complete", "unreadable", "partial", "good probe", "failed probe"} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			one := w.transition("switch", service("api"), service("web"))
			one.RetrySeconds = 0
			if strings.Contains(name, "probe") {
				one.Probes = []rollout.Probe{probe("sessions")}
			}
			w.apply["switch"] = func() int32 { return rollout.Unsettled }
			w.propose(one)
			w.advance()
			first := w.stopped("switch", rollout.Unknown, "supervisor").Occurrence()
			w.reach(one)
			w.unread["service:web"] = name == "unreadable"
			if name == "partial" {
				w.held["service:web"] = "v1"
			}
			w.advance()
			if len(w.claims) != 2 {
				t.Fatal("freed a still active writer")
			}
			d := rollout.Decision{ID: "ended", Settled: "supervisor-ended", Actor: "owner", Reason: "looked at it"}
			// Lose the release of the original claim after recording the decision.
			dispatcher := w.dispatcher()
			dispatcher.Commands = &interruptedClaims{w, "before free"}
			if _, err := dispatcher.Decide(t.Context(), w.ledger(), "switch", d); !errors.Is(err, errCrashed) {
				t.Fatalf("missed interruption: %v", err)
			}
			if len(w.claims) != 2 {
				t.Fatal("lost original claims before replay")
			}
			w.mustDecide("switch", d)
			l := w.ledger()
			p := l.Find("switch")
			if len(w.claims) != 0 || p.Unsettled() {
				t.Fatal("still waiting for the supervisor")
			}
			if name == "partial" || name == "unreadable" {
				if p.Stop == nil || p.Occurrence() != first || len(p.Receipts) != 1 || !p.Uncertain() {
					t.Fatalf("lost partial settlement: %s", show(p))
				}
				return
			}
			if !p.Confirmed() || p.Stop != nil || p.Done() != (name == "complete") {
				t.Fatalf("confirmed=%v stop=%v done=%v", p.Confirmed(), p.Stop, p.Done())
			}
			if name == "failed probe" {
				w.healthy["sessions"] = "broken"
			}
			w.advance()
			if name == "failed probe" {
				p = w.stopped("switch", rollout.Failed, "sessions")
				if p.Occurrence() == first || !slices.Equal(p.Choices(), []string{"verify"}) {
					t.Fatal("probe failure needs its own actionable stop")
				}
				w.mustDecide("switch", rollout.Decision{ID: "again", Verify: true})
				w.healthy["sessions"] = "good"
				w.advance()
			}
			w.done("switch")
			w.wrote("switch")
		})
	}
}

func TestLedgerSilentCanaryRefresh(t *testing.T) {
	w := newWorld(t)
	canary := w.transition("canary", service("one"))
	canary.Probes, canary.RetrySeconds = []rollout.Probe{probe("remote")}, 0
	next := w.transition("controller", service("two"))
	next.After = []string{"canary"}
	w.propose(canary)
	w.advance()
	w.done("canary")
	w.pass(time.Hour)
	w.propose(next)
	// Exit zero with no verdict from the adapter.
	w.healthy["remote"] = "\n"
	w.advance()
	w.stopped("controller", rollout.Unknown, "canary is no longer healthy")
	w.advance()
	w.wrote("canary")
	w.healthy["remote"] = "good"
	w.mustDecide("controller", rollout.Decision{ID: "again"})
	w.advance()
	w.done("controller")
	w.wrote("canary", "controller")
}

// The two Releases have independent durable ledgers and one resource claim table.
// Reload A after its decision while B can still put the service back.
func TestLedgerReleasedWriter(t *testing.T) {
	for _, mode := range []string{"settle", "advance", "read back", "already installed"} {
		t.Run(mode, func(t *testing.T) {
			a, b := newWorld(t), newWorld(t)
			b.held, b.claims = a.held, a.claims
			b.record = []byte(`{"release":"second"}`)
			const key = "service:api"
			one := a.transition("A", service("api"))
			one.Apply.Binding.Repeatable = true
			a.apply["A"] = func() int32 { return 3 }
			a.propose(one)
			a.advance()
			first := a.stopped("A", rollout.Failed, "exited with 3").Occurrence()
			if len(a.claims) != 0 || a.held[key] != "v1" {
				t.Fatal("A has not given up the resource")
			}

			b.propose(b.guardedSwitch(service("api")))
			b.crashes("before the receipt")
			owner := b.ledger().Transitions[0].Operation
			if b.claims[key] != owner || b.held[key] != "v2" || !b.starts[0].Restore {
				t.Fatal("B has no provisional installation")
			}
			reads := len(a.limits)
			switch mode {
			case "settle":
				if err := a.decide("A", rollout.Decision{ID: "late", Settled: "termination-observed"}); err == nil {
					t.Error("accepted settlement of a synchronous dispatch")
				}
			case "read back":
				a.mustDecide("A", rollout.Decision{ID: "again"})
				if _, err := a.dispatcher().ReadBack(t.Context(), a.ledger()); err != nil {
					t.Fatal(err)
				}
			default:
				a.mustDecide("A", rollout.Decision{ID: "again"})
				a.advance()
			}
			l := a.ledger()
			p := l.Find("A")
			if p.Done() || len(p.Receipts) != 0 || len(a.limits) != reads || a.claims[key] != owner {
				t.Errorf(
					"A read %d times, receipts %+v, done %v, claims %v",
					len(a.limits)-reads,
					p.Receipts,
					p.Done(),
					a.claims,
				)
			}
			a.wrote("A")
			if mode == "already installed" {
				b.advance()
				b.done("switch")
				a.advance()
				if a.done("A").Receipts[0].Changed {
					t.Error("A took credit for B's installation")
				}
				a.wrote("A")
				return
			}
			b.held[key] = "v1"
			b.recovered = &rollout.Recovered{Outcome: rollout.NotApplied, Detail: "restored"}
			b.advance()
			b.stopped("switch", rollout.Failed, "restored")
			if mode == "settle" {
				if a.stopped("A", rollout.Failed, "exited with 3").Occurrence() != first {
					t.Error("changed the original incident")
				}
				return
			}
			delete(a.apply, "A")
			a.advance()
			if !a.done("A").Receipts[0].Changed {
				t.Error("missed A's actual write")
			}
			a.wrote("A", "A")
		})
	}
}

// Replaying the settlement of a partial result may finish freeing its
// original claim. It cannot free another writer or a later retry of its own.
func TestLedgerSettlementReplayAfterRetry(t *testing.T) {
	w := newWorld(t)
	one := w.transition("A", service("api"))
	w.apply["A"] = func() int32 { return rollout.Unsettled }
	w.propose(one)
	w.advance()
	p := w.stopped("A", rollout.Unknown, "supervisor")
	d := rollout.Decision{ID: "ended", Settled: "supervisor-ended"}
	const key = "service:api"
	w.claims[key] = "B"
	reads := len(w.limits)
	if err := w.decide("A", d); err == nil || len(w.limits) != reads {
		t.Fatal("settled without owning the final read")
	}
	w.claims[key] = p.Operation
	w.mustDecide("A", d)
	w.claims[key] = "B"
	w.mustDecide("A", d)
	if w.claims[key] != "B" {
		t.Fatal("replay freed the other Release")
	}
	w.mustDecide("A", rollout.Decision{ID: "retry"})
	delete(w.claims, key)
	w.unread[key] = true
	w.advance()
	w.waits("A", "no route")
	retry := w.claims[key]
	if retry == "" || retry == p.Operation {
		t.Fatal("retry needs a distinct claim")
	}
	w.mustDecide("A", d)
	if w.claims[key] != retry {
		t.Fatal("replay freed the later retry")
	}
	w.unread[key] = false
	w.held[key] = "v2"
	w.pass(time.Minute)
	w.advance()
	if w.done("A").Receipts[0].Changed || len(w.claims) != 0 {
		t.Fatal("later presence was attributed to the ended writer or claim leaked")
	}
	w.wrote("A")
}

func TestLedgerRetriesAfterRestorationSettles(t *testing.T) {
	w := newWorld(t)
	one := w.guardedSwitch(service("controller"))
	one.Apply.Binding.Repeatable = true
	w.propose(one)
	w.crashes("before the receipt")
	first := w.ledger().Transitions[0].Attempts[0].Execution
	ended := w.runs[first]
	ended.Recovered = &rollout.Recovered{Outcome: rollout.RestorationPending, Detail: "restoration supervisor"}
	w.runs[first], w.keeps = ended, true
	w.held["service:controller"] = "v1"
	w.advance()
	w.stopped("switch", rollout.Unknown, "supervisor")
	w.mustDecide("switch", rollout.Decision{ID: "ended", Settled: "supervisor-ended"})
	w.wrote("switch")
	w.mustDecide("switch", rollout.Decision{ID: "again"})
	w.advance()
	w.done("switch")
	w.wrote("switch", "switch")
}

package rollout_test

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/joshsymonds/orrery/internal/delivery/publication"
	"github.com/joshsymonds/orrery/internal/delivery/rollout"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// TestJourney1Singleton: a tracked executable is published at once, verified once, and left alone afterwards.
func TestJourney1Singleton(t *testing.T) {
	b := newBench(t)
	p := plan(b.command(t, "canary"))
	p.Artifact.Tracked = b.tracked(t, accepted)
	b.start(t, p)
	state := b.advance(t)
	wantStatus(t, state, true, rollout.Healthy)
	wantAttempts(t, state.Effects[0].Attempts, rollout.Confirmed)
	wantHolds(t, p.Stages[0].Destinations[0].Path, accepted)
	installed := inode(t, p.Stages[0].Destinations[0].Path)

	b.advanceClock(t, 24*time.Hour)
	again := b.advance(t)
	if again.Version != state.Version || b.counted(t, "checks") != 1 || b.counted(t, "retrievals") != 0 ||
		inode(t, p.Stages[0].Destinations[0].Path) != installed {
		t.Fatalf("a finished rollout did more: version %d to %d, %d checks, %d retrievals",
			state.Version, again.Version, b.counted(t, "checks"), b.counted(t, "retrievals"))
	}
	receipt := state.Receipts()[0]
	if !receipt.Changed || receipt.Reconciled || receipt.Before != digestOf(earlier) ||
		receipt.Digest != digestOf(accepted) {
		t.Fatalf("receipt is %s", show(receipt))
	}
}

// TestJourney2FrozenRelease: one Release serves both Designs, and a later arrival cannot join it.
func TestJourney2FrozenRelease(t *testing.T) {
	b := newBench(t)
	p := plan(b.command(t, "canary"))
	first := b.start(t, p)
	if second := b.start(t, p); second.Version != first.Version {
		t.Fatalf("starting the same Release again wrote version %d after %d", second.Version, first.Version)
	}
	wider := plan(p.Stages[0].Destinations[0], b.command(t, "late"))
	held, err := b.recorded()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = b.engine().Start(t.Context(), wider, held); err == nil {
		t.Fatal("a third arrival changed the frozen Release")
	}
	state := b.advance(t)
	wantStatus(t, state, true, rollout.Healthy)
	wantHolds(t, wider.Stages[1].Destinations[0].Path, earlier)
	b.wantLinked(t, state)
}

// TestJourney3Authority: whatever stops a permit prevents the write, and the next opening is shown across a restart.
func TestJourney3Authority(t *testing.T) {
	morning := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	good := policy{Approvals: []string{"publish"}, LocalCheck: "passed"}
	for name, tc := range map[string]struct {
		change func(p *policy)
		reason string
		until  time.Time
	}{
		"closed window":    {func(p *policy) { p.Opens = morning.Add(time.Hour) }, "window is closed", morning.Add(time.Hour)},
		"hold":             {func(p *policy) { p.Hold = "held for a companion" }, "held for a companion", time.Time{}},
		"expired grant":    {func(p *policy) { p.GrantExpires = morning }, "expired", time.Time{}},
		"another approval": {func(p *policy) { p.Approvals = []string{"rollback"} }, `"publish"`, time.Time{}},
		"no approval":      {func(p *policy) { p.Approvals = nil }, `"publish"`, time.Time{}},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			d := b.command(t, "canary")
			changed := good
			tc.change(&changed)
			b.allow(t, changed)
			b.start(t, plan(d))
			before := inode(t, d.Path)
			state := b.advance(t)
			wantWait(t, state, tc.reason, tc.until)
			wantAttempts(t, state.Effects[0].Attempts)
			if b.counted(t, "retrievals") != 0 || inode(t, d.Path) != before {
				t.Fatal("work was done without a permit")
			}
			if again := b.advance(t); again.Version != state.Version {
				t.Fatal("an unchanged wait was recorded again")
			}
			if tc.until.IsZero() {
				return
			}
			b.advanceClock(t, time.Hour)
			wantStatus(t, b.advance(t), true, rollout.Healthy)
		})
	}
}

// TestUndefinedPlansAreRefused: nothing is recorded for a plan that leaves an effect or its authority undefined.
func TestUndefinedPlansAreRefused(t *testing.T) {
	for name, change := range map[string]func(p *rollout.Plan, d *rollout.Destination){
		"publisher":          func(_ *rollout.Plan, d *rollout.Destination) { d.Publisher = "" },
		"unknown publisher":  func(_ *rollout.Plan, d *rollout.Destination) { d.Publisher = "cloud" },
		"expected state":     func(_ *rollout.Plan, d *rollout.Destination) { d.Expect = "earlier" },
		"approvals":          func(_ *rollout.Plan, d *rollout.Destination) { d.Approvals = nil },
		"rollback approvals": func(_ *rollout.Plan, d *rollout.Destination) { d.Rollback.Approvals = nil },
		"health":             func(_ *rollout.Plan, d *rollout.Destination) { d.Verify.Checks = nil },
		"deadline":           func(_ *rollout.Plan, d *rollout.Destination) { d.Verify.DeadlineSeconds = 0 },
		"identity":           func(_ *rollout.Plan, d *rollout.Destination) { d.Verify.Running = rollout.Running{} },
		"another program":    func(_ *rollout.Plan, d *rollout.Destination) { d.Verify.Running.Command = []string{"/bin/true"} },
		"relative path":      func(_ *rollout.Plan, d *rollout.Destination) { d.Path = "example" },
		"unowned activation": func(_ *rollout.Plan, d *rollout.Destination) { d.Activate = []string{"/bin/true"} },
		"digest":             func(p *rollout.Plan, _ *rollout.Destination) { p.Artifact.Digest = "sha256:short" },
		"unnamed exposure": func(_ *rollout.Plan, d *rollout.Destination) {
			d.Exposes = []rollout.Exposure{{Resource: "controller"}}
		},
		"release": func(p *rollout.Plan, _ *rollout.Destination) { p.Release = "" },
		"repeated destination": func(p *rollout.Plan, _ *rollout.Destination) {
			p.Stages = append(p.Stages, p.Stages[0])
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			p := plan(b.command(t, "canary"))
			change(&p, &p.Stages[0].Destinations[0])
			_, err := b.engine().Start(t.Context(), p, nil)
			held, readErr := b.recorded()
			if err == nil || held != nil || readErr != nil {
				t.Fatalf("Start = %v, recorded %v, %v; want a refusal without a record", err, held, readErr)
			}
		})
	}
}

// TestJourney4MovedBase: a permit that was good when the intent was recorded and is not at the write prevents it. An
// unrelated Release still ships.
func TestJourney4MovedBase(t *testing.T) {
	b := newBench(t)
	d := b.command(t, "canary")
	b.start(t, plan(d))
	b.permitting = func(question int) {
		if question == 2 {
			b.allow(t, policy{Approvals: []string{"publish"}, LocalCheck: "passed", AssembledOn: "one", Base: "two"})
		}
	}
	state := b.advance(t)
	wantWait(t, state, "base moved", time.Time{})
	wantAttempts(t, state.Effects[0].Attempts, rollout.NotApplied)
	wantHolds(t, d.Path, earlier)

	other := newBench(t)
	other.start(t, plan(other.command(t, "unrelated")))
	wantStatus(t, other.advance(t), true, rollout.Healthy)

	b.allow(t, policy{Approvals: []string{"publish"}, LocalCheck: "passed", AssembledOn: "two", Base: "two"})
	state = b.advance(t)
	wantStatus(t, state, true, rollout.Healthy)
	wantAttempts(t, state.Effects[0].Attempts, rollout.NotApplied, rollout.Confirmed)
}

// TestJourney4ChangedTarget: a destination that no longer holds what was approved for replacement is left alone, also
// when it changes at the last moment.
func TestJourney4ChangedTarget(t *testing.T) {
	for name, at := range map[string]int{"before the rollout": 0, "before the intent": 1, "before the write": 2} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			d := b.command(t, "canary")
			b.start(t, plan(d))
			change := func(question int) {
				if question == at {
					write(t, d.Path+"-next", "#!/bin/sh\necho another\n", 0o700)
					if err := os.Rename(d.Path+"-next", d.Path); err != nil {
						t.Fatal(err)
					}
				}
			}
			change(0)
			b.permitting = change
			state := b.advance(t)
			wantStop(t, state, "canary", rollout.Failed, "")
			wantHolds(t, d.Path, "#!/bin/sh\necho another\n")
			if len(state.Receipts()) != 0 {
				t.Fatalf("receipts are %s", show(state.Receipts()))
			}
			write(t, d.Path, earlier, 0o700)
			b.permitting = nil
			b.retry(t, "restored")
			wantStatus(t, b.advance(t), true, rollout.Healthy)
		})
	}
}

// TestJourney5LostReply: a controller killed after the canary was replaced reads it back and never writes it again.
func TestJourney5LostReply(t *testing.T) {
	b := newBench(t)
	canary, fleet := b.command(t, "canary"), b.command(t, "fleet")
	b.start(t, plan(canary, fleet))
	b.crash(t, diesBeforeReceipt)
	wantHolds(t, canary.Path, accepted)
	installed := inode(t, canary.Path)

	state := b.advance(t)
	wantStatus(t, state, true, rollout.Healthy)
	wantAttempts(t, state.Effects[0].Attempts, rollout.Confirmed)
	receipt := state.Receipts()[0]
	if !receipt.Reconciled || !receipt.Changed || inode(t, canary.Path) != installed {
		t.Fatalf("the canary was not read back: %s", show(receipt))
	}
	if b.counted(t, "retrievals") != 1 {
		t.Fatalf("retrieved %d times", b.counted(t, "retrievals"))
	}
}

// TestJourney5LostIntent: an intent whose write never happened is closed as such, and one write follows.
func TestJourney5LostIntent(t *testing.T) {
	b := newBench(t)
	d := b.command(t, "canary")
	b.start(t, plan(d))
	b.crash(t, diesBeforeWrite)
	wantHolds(t, d.Path, earlier)
	state := b.advance(t)
	wantStatus(t, state, true, rollout.Healthy)
	wantAttempts(t, state.Effects[0].Attempts, rollout.NotApplied, rollout.Confirmed)
}

// TestUnknowableWriteStops: after a lost reply, a target that holds neither version is never overwritten.
func TestUnknowableWriteStops(t *testing.T) {
	b := newBench(t)
	d := b.command(t, "canary")
	b.start(t, plan(d, b.command(t, "fleet")))
	b.crash(t, diesBeforeReceipt)
	write(t, d.Path, "#!/bin/sh\necho another\n", 0o700)
	state := b.advance(t)
	wantStop(t, state, "canary", rollout.Unknown, "")
	wantAttempts(t, state.Effects[0].Attempts, rollout.Unknown)
	b.retry(t, "look-again")
	state = b.advance(t)
	wantStop(t, state, "canary", rollout.Unknown, "")
	wantHolds(t, d.Path, "#!/bin/sh\necho another\n")
	if state.Decisions[0].Cleared == nil {
		t.Fatal("the answered stop was lost")
	}
}

// TestJourney5StopsExpansion: a stale process, a failed journey and missing telemetry each keep the fleet untouched.
func TestJourney5StopsExpansion(t *testing.T) {
	for name, tc := range map[string]struct {
		change  func(d *rollout.Destination)
		outcome rollout.Outcome
		reason  string
	}{
		"stale process": {func(d *rollout.Destination) { d.Activate = nil }, rollout.Failed, "running"},
		"no process": {func(d *rollout.Destination) {
			d.Activate, d.Verify.Running.PIDFile = nil, d.Path+".missing"
		}, rollout.Unknown, "running"},
		"failed smoke journey": {func(d *rollout.Destination) {
			d.Verify.Checks = []rollout.Check{{Name: "smoke", Argv: []string{"/bin/sh", "-c", "echo refused; exit 3"}}}
		}, rollout.Failed, "smoke"},
		"missing telemetry": {func(d *rollout.Destination) {
			d.Verify.Checks = []rollout.Check{{Name: "telemetry", Argv: []string{"true"}, Expect: "errors 0"}}
		}, rollout.Unknown, "telemetry"},
		"unavailable check": {func(d *rollout.Destination) {
			d.Verify.Checks = []rollout.Check{{Name: "telemetry", Argv: []string{"/nonexistent/telemetry"}}}
		}, rollout.Unknown, "telemetry"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			canary, service := b.serve(t, "canary")
			tc.change(&canary)
			fleet := b.command(t, "fleet")
			p := plan(canary, fleet)
			_, second := services(t)
			p.Artifact.Digest = digestOf(second)
			b.start(t, p)
			var restarted <-chan struct{}
			if canary.Activate != nil {
				restarted = service.answer(t, 1)
			}
			state := b.advance(t)
			if restarted != nil {
				<-restarted
			}
			wantStop(t, state, "canary", tc.outcome, tc.reason)
			wantStatus(t, state, false, tc.outcome, "fleet")
			wantHolds(t, fleet.Path, earlier)
			if again := b.advance(t); again.Version != state.Version {
				t.Fatal("a stopped rollout went on")
			}
		})
	}
}

// TestJourney5Rollback: a rollback needs its own approval, runs and verifies the earlier program, and keeps the failure.
func TestJourney5Rollback(t *testing.T) {
	b := newBench(t)
	canary, service := b.serve(t, "canary")
	canary.Verify.Checks = []rollout.Check{{Name: "smoke", Argv: []string{"false"}}}
	fleet := b.command(t, "fleet")
	p := plan(canary, fleet)
	first, second := services(t)
	p.Artifact.Digest = digestOf(second)
	b.start(t, p)
	restarted := service.answer(t, 2)
	wantStop(t, b.advance(t), "canary", rollout.Failed, "smoke")
	wantHolds(t, canary.Path, second)

	b.rollback(t, "restore-canary", "canary")
	wantWait(t, b.advance(t), `"rollback"`, time.Time{})
	wantHolds(t, canary.Path, second)

	b.allow(t, policy{Approvals: []string{"rollback"}, LocalCheck: "passed"})
	state := b.advance(t)
	<-restarted
	wantHolds(t, canary.Path, first)
	wantHolds(t, fleet.Path, earlier)
	if got := state.Status(); !slices.Equal(got.Restored, []string{"canary"}) || got.Stop != nil || got.Released {
		t.Fatalf("status is %s; want the canary restored and nothing released", show(got))
	}
	publish, restore := state.Effects[0], state.Effects[len(state.Effects)-1]
	if publish.Verifications[0].Outcome != rollout.Failed || state.Decisions[0].Cleared == nil {
		t.Fatalf("the failure was lost: %s", show(state))
	}
	if restore.ID == publish.ID || restore.Receipt == nil || restore.Receipt.Digest != digestOf(first) ||
		restore.Verifications[0].Running.Digest != digestOf(first) ||
		restore.Verifications[0].Running.PID != service.running.Process.Pid {
		t.Fatalf("the rollback was not verified separately: %s", show(restore))
	}
	if again := b.rollback(t, "restore-canary", "canary"); again.Version != state.Version {
		t.Fatal("a repeated rollback request changed the record")
	}
}

// TestRollbackRefusals: a rollback is only accepted where it can be carried out.
func TestRollbackRefusals(t *testing.T) {
	b := newBench(t)
	canary, fleet := b.command(t, "canary"), b.command(t, "fleet")
	canary.Rollback = nil
	created := b.command(t, "created")
	if err := os.Remove(created.Path); err != nil {
		t.Fatal(err)
	}
	created.Expect = publication.Absent
	b.start(t, plan(canary, created, fleet))
	fleetCheck := b.advance(t)
	wantStatus(t, fleetCheck, true, rollout.Healthy)
	for name, destinations := range map[string][]string{
		"nothing named": nil, "undefined": {"canary"}, "nothing before": {"created"}, "unknown": {"elsewhere"},
	} {
		if _, err := b.engine().Rollback(t.Context(), fleetCheck, rollout.Decision{
			ID: name, Actor: "shipper", Reason: "test", Rollback: destinations,
		}); err == nil {
			t.Errorf("%s: the rollback was accepted", name)
		}
	}
}

// TestJourney6ReleasedAndUnhealthy: publication is a fact that a failed criterion does not undo, nor the reverse.
func TestJourney6ReleasedAndUnhealthy(t *testing.T) {
	b := newBench(t)
	d := b.command(t, "only")
	d.Verify.Checks[0].Expect = "something else"
	b.start(t, plan(d))
	state := b.advance(t)
	wantStatus(t, state, true, rollout.Failed)
	wantStop(t, state, "only", rollout.Failed, "smoke")
	kinds := make(map[rollout.EventKind]int)
	for _, event := range b.told(t, "second") {
		kinds[event.Kind]++
	}
	want := map[rollout.EventKind]int{
		rollout.ReceiptEvent: 1, rollout.ReleasedEvent: 1, rollout.HealthEvent: 1, rollout.StoppedEvent: 1,
	}
	if !maps.Equal(kinds, want) {
		t.Fatalf("reported %v, want %v", kinds, want)
	}
	checks := b.counted(t, "checks")
	b.advanceClock(t, 24*time.Hour)
	if late := b.advance(t); late.Version != state.Version || b.counted(t, "checks") != checks {
		t.Fatal("a late event restarted work")
	}
}

// TestJourney7OnePackage: three services take the same package, retrieved or built once although the controller dies on
// the way, and each running process is identified.
func TestJourney7OnePackage(t *testing.T) {
	b := newBench(t)
	var stage rollout.Stage
	restarted := make([]<-chan struct{}, 0, 3)
	supervisors := map[string]*supervisor{}
	stage.Name = "fleet"
	for _, id := range []string{"one", "two", "three"} {
		d, service := b.serve(t, id)
		stage.Destinations = append(stage.Destinations, d)
		supervisors[id] = service
		restarted = append(restarted, service.answer(t, 1))
	}
	_, second := services(t)
	b.start(t, rollout.Plan{
		Release:  "example-release",
		Artifact: rollout.Artifact{Digest: digestOf(second)},
		Stages:   []rollout.Stage{stage},
	})
	b.crash(t, diesBeforeReceipt)
	state := b.advance(t)
	for _, done := range restarted {
		<-done
	}
	wantStatus(t, state, true, rollout.Healthy)
	if got := b.counted(t, "retrievals"); got != 1 {
		t.Fatalf("retrieved %d times, want once", got)
	}
	for _, e := range state.Effects {
		seen := e.Verifications[0].Running
		if seen.Digest != digestOf(second) || seen.PID != supervisors[e.Destination].running.Process.Pid {
			t.Errorf("%s runs %s, want %s", e.Destination, show(seen), digestOf(second))
		}
	}
}

// TestJourney10SharedReceipt: a controller killed between telling two Directors gives both the same receipt, writes once
// and pays no attention to a later change of the target.
func TestJourney10SharedReceipt(t *testing.T) {
	b := newBench(t)
	d := b.command(t, "only")
	b.start(t, plan(d))
	b.crash(t, diesBetweenReports)
	installed := inode(t, d.Path)
	if first, second := len(b.told(t, "first")), len(b.told(t, "second")); first != 1 || second != 0 {
		t.Fatalf("told %d and %d events before the crash, want one and none", first, second)
	}
	state := b.advance(t)
	wantStatus(t, state, true, rollout.Healthy)
	wantAttempts(t, state.Effects[0].Attempts, rollout.Confirmed)
	if inode(t, d.Path) != installed {
		t.Fatal("the destination was written again")
	}
	b.wantLinked(t, state)

	write(t, d.Path, "#!/bin/sh\necho changed later\n", 0o700)
	if late := b.advance(t); late.Version != state.Version {
		t.Fatal("a later change of the target reopened the rollout")
	}
}

// wantLinked checks that both Directors were told of exactly the recorded receipts.
func (b *bench) wantLinked(t *testing.T, state rollout.State) {
	t.Helper()
	for _, director := range []string{"first", "second"} {
		var got []rollout.Receipt
		for _, event := range b.told(t, director) {
			if event.Kind == rollout.ReceiptEvent {
				got = append(got, *event.Receipt)
			}
		}
		if show(got) != show(state.Receipts()) {
			t.Fatalf("%s was told of %s, want %s", director, show(got), show(state.Receipts()))
		}
	}
}

// TestHealthDeadline: a check that hangs is ended by the deadline, and the outcome is unknown.
func TestHealthDeadline(t *testing.T) {
	b := newBench(t)
	d := b.command(t, "canary")
	started, never := b.path("started"), b.path("never")
	for _, pipe := range []string{started, never} {
		if err := unix.Mkfifo(pipe, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	d.Verify.Checks = []rollout.Check{{
		Name: "telemetry", Argv: []string{"/bin/sh", "-c", `echo go >"$0"; read -r _ <"$1"`, started, never},
	}}
	fleet := b.command(t, "fleet")
	b.start(t, plan(d, fleet))
	advanced := make(chan error, 1)
	go func() {
		_, err := os.ReadFile(started)
		advanced <- errors.Join(err, b.drive.Advance(time.Minute))
	}()
	finished := make(chan rollout.State, 1)
	held, err := b.recorded()
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		state, advanceErr := b.engine().Advance(t.Context(), *held)
		if advanceErr != nil {
			t.Error(advanceErr)
		}
		finished <- state
	}()
	guard, stop := waittest.Guard(t)
	defer stop()
	select {
	case state := <-finished:
		if err = <-advanced; err != nil {
			t.Fatal(err)
		}
		wantStop(t, state, "canary", rollout.Unknown, "telemetry")
		wantHolds(t, fleet.Path, earlier)
	case <-guard:
		t.Fatal("the hung check outlived its deadline")
	}
}

// TestHealthRetriesUntilTheOriginalDeadline: the time allowed for health is not renewed by looking again or restarting.
func TestHealthRetriesUntilTheOriginalDeadline(t *testing.T) {
	b := newBench(t)
	d := b.command(t, "canary")
	ready := b.path("ready")
	d.Verify.Checks = []rollout.Check{{Name: "ready", Argv: []string{"/bin/sh", "-c", `[ -e "$0" ]`, ready}}}
	d.Verify.RetrySeconds = 25
	b.start(t, plan(d))
	begun := b.clock.Now()
	wantWait(t, b.advance(t), "ready", begun.Add(25*time.Second))
	b.advanceClock(t, 25*time.Second)
	wantWait(t, b.advance(t), "ready", begun.Add(50*time.Second))
	b.advanceClock(t, 25*time.Second)
	state := b.advance(t)
	wantStop(t, state, "canary", rollout.Failed, "ready")
	if got := state.Effects[0].Verifications[0]; got.Tries != 3 || !got.Deadline.Equal(begun.Add(time.Minute)) {
		t.Fatalf("verification is %s; want three looks within one minute", show(got))
	}

	write(t, ready, "", 0o600)
	b.retry(t, "service-repaired")
	state = b.advance(t)
	wantStatus(t, state, true, rollout.Healthy)
	if got := state.Effects[0].Verifications; len(got) != 2 || got[0].Outcome != rollout.Failed {
		t.Fatalf("verifications are %s; want the failure kept", show(got))
	}
}

// TestHealthDeadlinePassesWhileDown: a failure recorded before the deadline stands, although health would pass now.
func TestHealthDeadlinePassesWhileDown(t *testing.T) {
	b := newBench(t)
	d := b.command(t, "canary")
	d.Verify.RetrySeconds = 10
	d.Verify.Checks[0].Argv[2] = `echo once >>"$0"; [ $(wc -l <"$0") -gt 1 ] && "$1"`
	b.start(t, plan(d))
	b.advance(t)
	b.advanceClock(t, 2*time.Minute)
	state := b.advance(t)
	wantStop(t, state, "canary", rollout.Failed, "deadline")
	if b.counted(t, "checks") != 1 {
		t.Fatal("a check ran after the deadline")
	}
}

// TestOfflineRequirements: a required destination that is away is never dropped and holds back later stages. An optional
// one does not.
func TestOfflineRequirements(t *testing.T) {
	for name, optional := range map[string]bool{"required": false, "optional": true} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			laptop, fleet := b.command(t, "laptop"), b.command(t, "fleet")
			laptop.Optional = optional
			// Nobody could read it when the Release was planned. It returns with the earlier software.
			laptop.Expect = ""
			b.start(t, plan(laptop, fleet))
			dir := filepath.Dir(laptop.Path)
			if err := os.Rename(dir, dir+"-away"); err != nil {
				t.Fatal(err)
			}
			state := b.advance(t)
			if got := state.Status(); !slices.Equal(got.Offline, []string{"laptop"}) || got.Stop != nil {
				t.Fatalf("status is %s; want the laptop offline", show(got))
			}
			if optional {
				wantStatus(t, state, true, rollout.Healthy)
				wantHolds(t, fleet.Path, accepted)
			} else {
				wantStatus(t, state, false, rollout.Pending, "laptop", "fleet")
				wantHolds(t, fleet.Path, earlier)
			}
			if err := os.Rename(dir+"-away", dir); err != nil {
				t.Fatal(err)
			}
			state = b.advance(t)
			wantStatus(t, state, true, rollout.Healthy)
			if len(state.Receipts()) != 2 || len(state.Waits) != 0 {
				t.Fatalf("the returned laptop was not published: %s", show(state.Status()))
			}
			if e := state.Effects[0]; e.Expect != digestOf(earlier) || !e.Receipt.Changed {
				t.Fatalf("want what the laptop held recorded as replaced: %s", show(e))
			}
		})
	}
}

// TestDroppedDestinations: a destination that nobody wants any more stops holding back the others. One that has the
// software stays part of the Release.
func TestDroppedDestinations(t *testing.T) {
	b := newBench(t)
	canary, laptop, fleet := b.command(t, "canary"), b.command(t, "laptop"), b.command(t, "fleet")
	b.start(t, plan(canary, laptop, fleet))
	dir := filepath.Dir(laptop.Path)
	if err := os.Rename(dir, dir+"-away"); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, b.advance(t), false, rollout.Pending, "laptop", "fleet")
	wantHolds(t, fleet.Path, earlier)

	recorded, err := b.recorded()
	if err != nil {
		t.Fatal(err)
	}
	state, err := b.engine().Drop(t.Context(), *recorded, []string{"canary", "laptop"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(state.Dropped, []string{"laptop"}) || len(state.Waits) != 0 {
		t.Fatalf("dropped %v and waits %v; want only the laptop dropped, and no wait", state.Dropped, state.Waits)
	}
	wantStatus(t, state, false, rollout.Pending, "fleet")

	if err := os.Rename(dir+"-away", dir); err != nil {
		t.Fatal(err)
	}
	state = b.advance(t)
	wantStatus(t, state, true, rollout.Healthy)
	wantHolds(t, canary.Path, accepted)
	wantHolds(t, fleet.Path, accepted)
	wantHolds(t, laptop.Path, earlier)
	if len(state.Receipts()) != 2 {
		t.Fatalf("want receipts for the canary and the fleet only: %s", show(state.Status()))
	}
	if state.Droppable([]string{"canary", "laptop", "fleet"}) {
		t.Fatal("a finished Release still offers to drop a destination")
	}
}

// TestConflictingControllers: a controller with an outdated record cannot write, and one that finds the destination
// claimed waits.
func TestConflictingControllers(t *testing.T) {
	b := newBench(t)
	d := b.command(t, "canary")
	outdated := b.start(t, plan(d))
	lease, err := publication.Claim(d.Path)
	if err != nil {
		t.Fatal(err)
	}
	wantWait(t, b.advance(t), "another publication", time.Time{})
	lease.Release()
	state, err := b.engine().Advance(t.Context(), outdated)
	if !errors.Is(err, errStale) || state.Version != outdated.Version {
		t.Fatalf("an outdated controller got version %d, error %v", state.Version, err)
	}
	wantHolds(t, d.Path, earlier)
	wantStatus(t, b.advance(t), true, rollout.Healthy)
}

// TestCompetingReleases: two Releases approved for the same earlier program cannot both replace it.
func TestCompetingReleases(t *testing.T) {
	b, rival := newBench(t), newBench(t)
	d := b.command(t, "canary")
	b.start(t, plan(d))
	other := plan(d)
	other.Release, other.Artifact.Digest = "rival-release", rival.trust(t, "#!/bin/sh\necho rival\n")
	rival.start(t, other)
	wantStatus(t, b.advance(t), true, rollout.Healthy)
	wantStop(t, rival.advance(t), "canary", rollout.Failed, "")
	wantHolds(t, d.Path, accepted)
}

// TestLostActivation: a restart whose result was lost is settled by what runs, and is only repeated on a decision.
func TestLostActivation(t *testing.T) {
	for name, dies := range map[string]bool{"it took effect": true, "it did not": false} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			d, service := b.serve(t, "canary")
			p := plan(d)
			first, second := services(t)
			p.Artifact.Digest = digestOf(second)
			b.start(t, p)
			restarted := service.answer(t, 1)
			b.crash(t, diesAfterActivation)
			<-restarted
			if dies {
				state := b.advance(t)
				wantStatus(t, state, true, rollout.Healthy)
				wantAttempts(t, state.Effects[0].Activations, rollout.Confirmed)
				return
			}
			// Another process of the earlier program stands for a restart that never happened.
			write(t, d.Path+"-first", first, 0o700)
			service.path = d.Path + "-first"
			service.restart(t)
			// While the directory is claimed, the controller that asked for the restart may still be at it.
			lease, err := publication.Claim(d.Path)
			if err != nil {
				t.Fatal(err)
			}
			state := b.advance(t)
			lease.Release()
			wantWait(t, state, "another publication", time.Time{})
			wantAttempts(t, state.Effects[0].Activations, rollout.Intended)
			state = b.advance(t)
			wantStop(t, state, "canary", rollout.Unknown, "activation")
			wantAttempts(t, state.Effects[0].Activations, rollout.Unknown)
			service.path = d.Path
			restarted = service.answer(t, 1)
			b.retry(t, "restart-again")
			state = b.advance(t)
			<-restarted
			wantStatus(t, state, true, rollout.Healthy)
			wantAttempts(t, state.Effects[0].Activations, rollout.Unknown, rollout.Confirmed)
		})
	}
}

// TestFailedReportIsRepeated: a report that fails is kept and repeated without repeating the publication.
func TestFailedReportIsRepeated(t *testing.T) {
	b := newBench(t)
	d := b.command(t, "canary")
	held := b.start(t, plan(d))
	b.reportErr = errors.New("store unavailable")
	if _, err := b.engine().Advance(t.Context(), held); !errors.Is(err, b.reportErr) {
		t.Fatalf("Advance = %v, want the failed report", err)
	}
	installed := inode(t, d.Path)
	b.reportErr = nil
	state := b.advance(t)
	wantStatus(t, state, true, rollout.Healthy)
	b.wantLinked(t, state)
	if inode(t, d.Path) != installed || len(state.Unreported) != 0 {
		t.Fatalf("the publication was repeated or a report is still due: %s", show(state.Unreported))
	}
}

// TestRetryCoversAChangedDestination: a decision about a destination that another program changed covers what it holds at
// that moment. A later change stops the rollout again.
func TestRetryCoversAChangedDestination(t *testing.T) {
	b := newBench(t)
	d := b.command(t, "canary")
	b.start(t, plan(d))
	change := func(content string) {
		t.Helper()
		if err := os.WriteFile(d.Path, []byte(content), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	change("first")
	wantStop(t, b.advance(t), "canary", rollout.Failed, "does not hold the expected content")
	b.retry(t, "one")
	change("second")
	wantStop(t, b.advance(t), "canary", rollout.Failed, "does not hold the expected content")
	wantHolds(t, d.Path, "second")
	b.retry(t, "two")
	wantStatus(t, b.advance(t), true, rollout.Healthy)
}

// TestDecisionsAreRecordedOnce: a decision answers one Stop, and its ID cannot be reused for another.
func TestDecisionsAreRecordedOnce(t *testing.T) {
	b := newBench(t)
	d := b.command(t, "canary")
	d.Verify.Checks[0].Expect = "something else"
	b.start(t, plan(d))
	state := b.advance(t)
	retried := b.retry(t, "one")
	if again := b.retry(t, "one"); again.Version != retried.Version {
		t.Fatal("a repeated decision changed the record")
	}
	if _, err := b.engine().
		Retry(t.Context(), retried, rollout.Decision{ID: "two", Actor: "shipper", Reason: "x"}); err == nil {
		t.Fatal("a retry was accepted with nothing stopped")
	}
	if _, err := b.engine().Rollback(t.Context(), retried, rollout.Decision{
		ID: "one", Actor: "shipper", Reason: "x", Rollback: []string{"canary"},
	}); err == nil {
		t.Fatal("a decision ID was reused")
	}
	if !strings.Contains(show(retried.Decisions), show(state.Stop)) {
		t.Fatalf("the decision lost what it answered: %s", show(retried.Decisions))
	}
}

// TestRollbackReadsBackALostWrite: a rollback of one destination also establishes what a lost write did at another, so
// that the new software there is on record and can be restored too.
func TestRollbackReadsBackALostWrite(t *testing.T) {
	for name, dies := range map[string]string{"written": diesBeforeReceipt, "not written": diesBeforeWrite} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			canary, fleet := b.command(t, "canary"), b.command(t, "fleet")
			b.start(t, plan(canary, fleet))
			good := policy{Approvals: []string{"publish", "rollback"}, LocalCheck: "passed"}
			b.permitting = func(question int) {
				if question == 3 {
					held := good
					held.Hold = "held"
					b.allow(t, held)
				}
			}
			wantWait(t, b.advance(t), "held", time.Time{})
			b.permitting = nil
			b.allow(t, good)
			b.crash(t, dies)

			b.rollback(t, "restore-canary", "canary")
			state := b.advance(t)
			wantHolds(t, canary.Path, earlier)
			if dies == diesBeforeWrite {
				wantAttempts(t, state.Effects[1].Attempts, rollout.NotApplied)
				wantHolds(t, fleet.Path, earlier)
				return
			}
			if state.Effects[1].Receipt == nil || !state.Effects[1].Receipt.Reconciled {
				t.Fatalf("the lost write was not read back: %s", show(state.Effects[1]))
			}
			b.rollback(t, "restore-fleet", "fleet")
			state = b.advance(t)
			wantHolds(t, fleet.Path, earlier)
			if got := state.Status(); !slices.Equal(got.Restored, []string{"canary", "fleet"}) {
				t.Fatalf("status is %s; want both restored", show(got))
			}
		})
	}
}

// TestCancellationIsNotAHealthResult: ending a call during a check leaves the verification open, with its deadline. When
// that passes before the next look, health is unknown and holds back the next stage, although a look would pass now.
func TestCancellationIsNotAHealthResult(t *testing.T) {
	for name, later := range map[string]time.Duration{"in time": 30 * time.Second, "too late": 2 * time.Minute} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			d, fleet := b.command(t, "canary"), b.command(t, "fleet")
			started, never := b.path("started"), b.path("never")
			for _, pipe := range []string{started, never} {
				if err := unix.Mkfifo(pipe, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			block := `[ -e "$2" ] && exit 0; echo go >"$0"; read -r _ <"$1"`
			ready := b.path("ready")
			d.Verify.Checks = []rollout.Check{
				{Name: "health", Argv: []string{"/bin/sh", "-c", block, started, never, ready}},
			}
			held := b.start(t, plan(d, fleet))
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			paused := errors.New("paused by the owner")
			go func() {
				if _, err := os.ReadFile(started); err == nil {
					cancel(paused)
				}
			}()
			state, err := b.engine().Advance(ctx, held)
			if !errors.Is(err, paused) {
				t.Fatalf("Advance = %v, want %v", err, paused)
			}
			if got := state.Effects[0].Verifications; state.Stop != nil || len(got) != 1 ||
				got[0].Outcome != rollout.Pending {
				t.Fatalf("a pause was taken for a result: %s", show(state))
			}
			write(t, ready, "", 0o600)
			b.advanceClock(t, later)
			state = b.advance(t)
			if later > time.Minute {
				wantStop(t, state, "canary", rollout.Unknown, "deadline")
				wantHolds(t, fleet.Path, earlier)
			} else {
				wantStatus(t, state, true, rollout.Healthy)
			}
			if got := state.Effects[0].Verifications; len(got) != 1 {
				t.Fatalf("the verification was started over: %s", show(got))
			}
		})
	}
}

// TestReadBackWritesNothing: a Release that may not go on still learns what became of its lost write.
func TestReadBackWritesNothing(t *testing.T) {
	for dies, want := range map[string]rollout.Outcome{
		diesBeforeReceipt: rollout.Confirmed, diesBeforeWrite: rollout.NotApplied,
	} {
		t.Run(dies, func(t *testing.T) {
			b := newBench(t)
			canary, fleet := b.command(t, "canary"), b.command(t, "fleet")
			b.start(t, plan(canary, fleet))
			b.crash(t, dies)
			held, err := b.recorded()
			if err != nil || !held.Uncertain() {
				t.Fatalf("want an unknown result to begin with: %s %v", show(held), err)
			}
			dir := filepath.Dir(canary.Path)
			if err = os.Rename(dir, dir+"-away"); err != nil {
				t.Fatal(err)
			}
			state, err := b.engine().ReadBack(t.Context(), *held)
			if err != nil || !state.Uncertain() || len(state.Waits) != 1 {
				t.Fatalf("an unreachable destination tells nothing: %s %v", show(state), err)
			}
			if err = os.Rename(dir+"-away", dir); err != nil {
				t.Fatal(err)
			}
			state, err = b.engine().ReadBack(t.Context(), state)
			if err != nil || state.Uncertain() || state.Effects[0].Attempts[0].Outcome != want {
				t.Fatalf("got %s and %v, want the attempt %s", show(state.Effects[0]), err, want)
			}
			wantAttempts(t, state.Effects[1].Attempts)
			wantHolds(t, fleet.Path, earlier)
		})
	}
}

// TestDecisionsDuringAHealthCheck: a revocation recorded while the canary is checked stops the next stage. A look that is
// not due yet does not run again.
func TestDecisionsDuringAHealthCheck(t *testing.T) {
	b := newBench(t)
	canary, fleet := b.command(t, "canary"), b.command(t, "fleet")
	ready := b.path("ready")
	canary.Verify.RetrySeconds = 20
	canary.Verify.Checks = append(canary.Verify.Checks,
		rollout.Check{Name: "ready", Argv: []string{"/bin/sh", "-c", `[ -e "$0" ]`, ready}})
	held := b.start(t, plan(canary, fleet))
	e := b.engine()
	e.Outside = func(_ context.Context, step func()) error {
		step()
		b.allow(t, policy{LocalCheck: "passed"})
		return nil
	}
	state, err := e.Advance(t.Context(), held)
	if err != nil {
		t.Fatal(err)
	}
	wantWait(t, state, "ready", b.clock.Now().Add(20*time.Second))
	if again, againErr := e.Advance(t.Context(), state); againErr != nil || again.Version != state.Version {
		t.Fatalf("a look that is not due changed the record: %s %v", show(again), againErr)
	}
	write(t, ready, "", 0o600)
	b.advanceClock(t, 20*time.Second)
	if state, err = e.Advance(t.Context(), state); err != nil {
		t.Fatal(err)
	}
	wantWait(t, state, "approval", time.Time{})
	if !state.Waits[0].Refused || !state.Active() {
		t.Fatalf("want a refusal that a decision can lift: %s", show(state.Waits))
	}
	wantHolds(t, fleet.Path, earlier)

	lost := errors.New("the record cannot be read")
	b.allow(t, policy{Approvals: []string{"publish"}, LocalCheck: "passed"})
	e.Outside = func(context.Context, func()) error { return lost }
	if _, err = e.Advance(t.Context(), state); !errors.Is(err, lost) {
		t.Fatalf("Advance = %v, want %v", err, lost)
	}
}

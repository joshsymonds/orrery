package enginehost

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/joshsymonds/orrery/internal/grants"
)

func TestMemberAdmissionDuringSlowReview(t *testing.T) {
	ctx := t.Context()
	cmd := newCommandFixture(t, nil, "")
	fixture, broker := proofWithBroker(t, grants.Config{
		Store: cmd.st, Hosts: map[string]grants.HostProcesses{commandHostName: nil}, MemberAdmission: true,
	})
	cmd.runs.cfg.Pools = broker
	cmd.runs.cfg.Environ = fixture.executor.Captures.captures.environ
	f := fleetWardenWithStore(t, cmd.st, "")
	observed := observedMemberBroker{broker, make(chan error, 4)}
	f.warden.cfg.Broker = observed
	broker.OnFleetWake(func(w grants.FleetWake) { f.warden.Wake(ctx, w) })

	slow := submitMemberCommand(t, cmd.runs, cmd.events, "slow")
	first := f.nextMemberStep()
	interactive := submitMemberCommand(t, cmd.runs, cmd.events, "interactive")
	second := f.nextMemberStep()
	for i, id := range []string{slow, interactive} {
		prompt := f.prompt(i)
		if !strings.Contains(prompt, fmt.Sprintf("row 1 request=%q", id)) ||
			strings.Contains(prompt, "row 2 request=") {
			t.Fatalf("step %d did not exclusively offer %s", i+1, id)
		}
		if key, _, err := cmd.st.LastAttempt(ctx, id); err != nil || key.AttemptID != "" {
			t.Fatalf("attempt before ruling %+v, %v", key, err)
		}
	}

	const approve = `{"status":"done","decisions":[{"rows":[1],"choice":"approve","place":1,"reason":"room"}]}`
	// Holds arriving after both snapshots still control the live placement.
	for _, m := range []string{"m1", "m2"} {
		if err := broker.Hold(ctx, "origin", m); err != nil {
			t.Fatal(err)
		}
	}
	f.steps.end(second, wardenDoneRow(approve))
	if err := <-observed.applied; err != nil {
		t.Fatal(err)
	}
	if status := broker.Status(); len(status.Holds) != 2 || len(status.Pools) != 1 ||
		len(status.Pools[0].Waiters) != 2 || status.Pools[0].Waiters[1].Reason != grants.WaitMembers {
		t.Fatalf("approval should still wait for a held member: %+v", status)
	}
	if err := broker.Free(ctx, "origin", "m1"); err != nil {
		t.Fatal(err)
	}
	checkMemberExecution(t, cmd.st, cmd.events, interactive, cmd.next())
	if pending := broker.MemberOffers(); len(pending) != 1 || pending[0].RequestID != slow {
		t.Fatalf("pending after independent command %+v", pending)
	}
	if err := cmd.runs.Stop(ctx, slow, "withdrawn"); err != nil {
		t.Fatal(err)
	}
	if e := cmd.next(); e.ev.Ended == nil || commandRunID(e.id) != slow || e.ev.Ended.State != commandStopped {
		t.Fatalf("withdrawal %+v", e)
	}
	f.steps.end(first, wardenDoneRow(approve))
	if err := <-observed.applied; !errors.Is(err, grants.ErrStaleMemberOffer) {
		t.Fatalf("late approval of withdrawn work: %v", err)
	}
	f.warden.drives.Wait()
	if len(f.steps.stepStarts()) != 2 || len(f.timers.delays) != 0 {
		t.Fatal("extra review or retry")
	}
}

func overlappingReviews(t *testing.T, run func(*testing.T, *wardenFakeSteps, *burstBroker, func(int))) {
	t.Helper()
	getenv := wardenTestGetenv(t)
	synctest.Test(t, func(t *testing.T) {
		steps := newWardenFakeSteps()
		offers := memberBurst(17)
		lab := &burstBroker{grants.NewBroker(grants.Config{}), offers[:1], make(chan []grants.MemberDecision, 4)}
		defer lab.Close()
		warden := NewFleetWarden(FleetWardenConfig{
			Broker: lab, Steps: steps, Getenv: getenv,
			Home: func(context.Context) (string, error) { return fleetTestHome, nil },
		})
		defer warden.Close()
		wake := func(want int) {
			t.Helper()
			warden.Wake(t.Context(), grants.FleetWake{Reasons: []grants.FleetWakeReason{grants.FleetWakeMember}})
			synctest.Wait()
			if got := len(steps.stepStarts()); got != want {
				t.Fatalf("%d offers, got %d reviews, want %d", len(lab.offers), got, want)
			}
		}
		wake(1)
		wake(1)
		lab.offers = offers[:2]
		wake(2)
		run(t, steps, lab, wake)
	})
}

func TestMemberReviewWakeCoalescing(t *testing.T) {
	overlappingReviews(t, func(t *testing.T, steps *wardenFakeSteps, lab *burstBroker, wake func(int)) {
		t.Helper()
		offers := lab.offers[:cap(lab.offers)]
		for i := 3; i <= len(offers); i++ {
			lab.offers = offers[:i]
			wake(2)
		}
		steps.end(<-steps.starts, wardenDoneRow(memberWait))
		synctest.Wait()
		lab.expectWait(t, 0, 1)
		starts := steps.stepStarts()
		if len(starts) != 3 || !strings.Contains(starts[2].Prompt, `row 1 request="job-002"`) ||
			!strings.Contains(starts[2].Prompt, `row 15 request="job-016"`) {
			t.Fatal("lost, duplicated or fragmented the pending burst")
		}
	})
}

func TestMemberReviewCorrectionsOverlap(t *testing.T) {
	overlappingReviews(t, func(t *testing.T, steps *wardenFakeSteps, lab *burstBroker, _ func(int)) {
		t.Helper()
		empty := wardenDoneRow(`{"status":"done","decisions":[]}`)
		for i := range 2 {
			steps.end(<-steps.starts, empty)
			synctest.Wait()
			starts := steps.stepStarts()
			if len(starts) != i+3 || !strings.Contains(starts[i+2].Prompt, "return at least one ruling") ||
				!strings.Contains(starts[i+2].Prompt, lab.offers[i].RequestID) {
				t.Fatal("missing page correction")
			}
		}
		for range 2 {
			steps.end(<-steps.starts, empty)
			synctest.Wait()
		}
		if len(steps.stepStarts()) != 4 || len(lab.got) != 0 {
			t.Fatal("lost a concurrent correction, started extra reviews or applied a rejected answer")
		}
	})
}

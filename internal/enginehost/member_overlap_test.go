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
		if !strings.Contains(prompt, fmt.Sprintf("row 1 request=%q", id)) || strings.Contains(prompt, "row 2 request=") {
			t.Fatalf("step %d did not exclusively offer %s", i+1, id)
		}
		if key, _, err := cmd.st.LastAttempt(ctx, id); err != nil || key.AttemptID != "" {
			t.Fatalf("attempt before ruling %+v, %v", key, err)
		}
	}

	const approve = `{"status":"done","decisions":[{"rows":[1],"choice":"approve","place":1,"reason":"room"}]}`
	f.steps.end(second, wardenDoneRow(approve))
	if err := <-observed.applied; err != nil {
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

func TestMemberReviewWakeCoalescing(t *testing.T) {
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

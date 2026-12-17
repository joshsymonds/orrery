package enginehost

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
)

type memberLab struct {
	*grants.Broker
	got chan []grants.MemberDecision
}

func (l *memberLab) MemberOffers() []grants.MemberOffer {
	return []grants.MemberOffer{
		{
			Token:    "current",
			Project:  "sample",
			Origin:   "worker",
			Expected: grants.Expectation{PeakBytes: 123456},
			Places:   []grants.MemberPlace{{Machine: "worker"}},
		},
	}
}
func (l *memberLab) DecideMembers(ctx context.Context, d []grants.MemberDecision) error {
	if ctx.Err() != nil {
		return context.Canceled
	}
	l.got <- d
	return nil
}

func TestMemberWardenStep(t *testing.T) {
	f := newFleetWardenTest(t, "")
	lab := &memberLab{f.broker, make(chan []grants.MemberDecision, 1)}
	f.warden.cfg.Broker = lab
	f.wake(grants.FleetWakeMember)
	id := <-f.steps.starts
	start := f.steps.stepStarts()[0]
	if !strings.Contains(start.Prompt, "123456") || !strings.Contains(start.Prompt, "current") || !start.ReadOnly {
		t.Fatal("missing member request on read-only step")
	}
	if err := checkStepSchema(start.Schema); err != nil {
		t.Fatal(err)
	}
	const result = `{"status":"done","decisions":[{"token":"current","choice":"approve","place":1,"seconds":0,"reason":"idle"}]}`
	if err := validateReturn(start.Schema, []byte(result)); err != nil {
		t.Fatal(err)
	}
	if bad := start.ReturnCheck(t.Context(), []byte(strings.Replace(result, "current", "old", 1))); len(bad) == 0 {
		t.Fatal("accepted wrong request")
	}
	f.steps.end(id, wardenDoneRow(result))
	select {
	case got := <-lab.got:
		if len(got) != 1 || got[0].Token != "current" {
			t.Fatal(got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("decision not delivered")
	}
}

func TestMemberWardenRetriesUnconfirmed(t *testing.T) {
	f := newFleetWardenTest(t, "")
	lab := &memberLab{f.broker, make(chan []grants.MemberDecision, 1)}
	f.warden.cfg.Broker = lab
	f.wake(grants.FleetWakeMember)
	first := <-f.steps.starts
	f.steps.end(first, wardenDoneRow(`{"status":"done","decisions":[]}`))
	select {
	case fire := <-f.timers.fires:
		fire <- wardenTestTime()
	case <-time.After(3 * time.Second):
		t.Fatal("no retry for invalid answer")
	}
	select {
	case next := <-f.steps.starts:
		if next == first {
			t.Fatal("reused failed step")
		}
	case <-lab.got:
		t.Fatal("failed decision reached broker")
	case <-time.After(3 * time.Second):
		t.Fatal("retry never started")
	}
}

package enginehost

import (
	"context"
	"errors"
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
			Token:    "req_X7V62L",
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
	if !strings.Contains(start.Prompt, "123456") || !strings.Contains(start.Prompt, "row 1 ") ||
		strings.Contains(start.Prompt, "req_X7V62L") ||
		!start.ReadOnly {
		t.Fatal("missing member request on read-only step")
	}
	for _, want := range []string{"caller stays asleep", "broker wakes you", "Do not ask the caller to resubmit"} {
		if !strings.Contains(start.Prompt, want) {
			t.Errorf("missing wait guidance %q", want)
		}
	}
	if err := checkStepSchema(start.Schema); err != nil {
		t.Fatal(err)
	}
	const result = `{"status":"done","decisions":[{"rows":[1],"choice":"approve","place":1,"seconds":0,"reason":"idle"}]}`
	if err := validateReturn(start.Schema, []byte(result)); err != nil {
		t.Fatal(err)
	}
	if bad := start.ReturnCheck(t.Context(), []byte(strings.Replace(result, "[1]", "[2]", 1))); len(bad) == 0 {
		t.Fatal("accepted wrong request")
	}
	f.steps.end(id, wardenDoneRow(result))
	select {
	case got := <-lab.got:
		if len(got) != 1 || got[0].Token != "req_X7V62L" {
			t.Fatal(got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("decision not delivered")
	}
}

func TestMemberWardenDefersToBroker(t *testing.T) {
	f := newFleetWardenTest(t, "")
	lab := &memberLab{f.broker, make(chan []grants.MemberDecision, 1)}
	f.warden.cfg.Broker = lab
	f.wake(grants.FleetWakeMember)
	id := <-f.steps.starts
	const result = `{"status":"done","decisions":[{"rows":[1],"choice":"wait","place":0,"seconds":17,"reason":"busy"}]}`
	f.steps.end(id, wardenDoneRow(result))
	select {
	case got := <-lab.got:
		want := grants.MemberDecision{Token: "req_X7V62L", Choice: "wait", Seconds: 17, Reason: "busy"}
		if len(got) != 1 || got[0] != want {
			t.Fatalf("broker received %+v, want %+v", got, want)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("deferral did not reach broker")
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

func TestMemberDenialIsTerminal(t *testing.T) {
	ended := make(chan struct{})
	close(ended)
	call := gateCall{cancel: func() {}, ended: ended, err: errors.Join(grants.ErrRefused, grants.ErrMemberDenied)}
	_, err := call.await(t.Context())
	if errors.Is(err, errGateUngranted) || !errors.Is(err, grants.ErrMemberDenied) {
		t.Fatalf("Warden denial classified as grant fault: %v", err)
	}
}

func TestLocalRulings(t *testing.T) {
	t.Parallel()
	for _, choice := range []string{"local_fast", "local_required"} {
		o := (&memberLab{}).MemberOffers()
		body := []byte(
			`{"status":"done","decisions":[{"rows":[1],"choice":"` + choice + `","place":1,"seconds":0,"reason":"local"}]}`,
		)
		if err := validateReturn(memberSchema, body); err != nil {
			t.Error(err)
		}
		if _, err := readMembers(o, body); err != nil {
			t.Error(err)
		}
		for _, p := range []grants.MemberPlace{{Machine: "other"}, {Machine: "worker", Runner: "restricted"}} {
			o[0].Places[0] = p
			if _, err := readMembers(o, body); err == nil {
				t.Errorf("%s allowed %+v", choice, p)
			}
		}
	}
}

func TestMemberDuringCapacityReview(t *testing.T) {
	f := newFleetWardenTest(t, "")
	lab := &memberLab{f.broker, make(chan []grants.MemberDecision, 1)}
	f.warden.cfg.Broker = lab
	f.wake(grants.FleetWakeNoRoom)
	capacity := <-f.steps.starts
	defer f.steps.end(capacity, wardenDoneRow(`{"status":"done"}`))
	f.wake(grants.FleetWakeMember)
	select {
	case id := <-f.steps.starts:
		f.steps.end(
			id,
			wardenDoneRow(
				`{"status":"done","decisions":[{"rows":[1],"choice":"local_fast","place":1,"seconds":0,"reason":"tiny"}]}`,
			),
		)
	case <-time.After(time.Second):
		t.Fatal("capacity review blocked admission")
	}
}

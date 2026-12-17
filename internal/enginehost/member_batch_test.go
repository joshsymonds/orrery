package enginehost

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
)

type burstBroker struct {
	*grants.Broker
	offers []grants.MemberOffer
	got chan []grants.MemberDecision
}

func (b *burstBroker) MemberOffers() []grants.MemberOffer {
	return b.offers
}

func (b *burstBroker) DecideMembers(_ context.Context, decisions []grants.MemberDecision) error {
	b.offers = b.offers[len(decisions):]
	b.got <- decisions
	return nil
}

func memberBurst(n int) []grants.MemberOffer {
	offers := make([]grants.MemberOffer, n)
	for i := range offers {
		offers[i] = grants.MemberOffer{
			Token: fmt.Sprintf("private-%d", i), RequestID: fmt.Sprintf("job-%03d", i),
			Origin: "box", Workload: "go test suite", Project: "example",
			Places: []grants.MemberPlace{{Machine:"box"}},
			Expected: grants.Expectation{PeakBytes: 123456},
		}
	}
	return offers
}

func TestMemberWardenBurst(t *testing.T) {
	f := newFleetWardenTest(t, "")
	lab := &burstBroker{f.broker, memberBurst(45), make(chan []grants.MemberDecision, 1)}
	f.warden.cfg.Broker = lab
	f.wake(grants.FleetWakeMember)
	id := <-f.steps.starts
	start := f.steps.stepStarts()[0]
	if !strings.Contains(start.Prompt, "job-044") || len(start.Prompt)>judgeBodyBytes {
		t.Fatal("presentation limit hid the end of a burst that should fit")
	}
	const result = `{"status":"done","decisions":[{"rows":[1,2,3,4,5,6],"choice":"wait","place":0,"seconds":42,"reason":"disk busy"}]}`
	if err := validateReturn(start.Schema, []byte(result)); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{"[]","[1,1]","[0]","[46]"} {
		if len(start.ReturnCheck(t.Context(), []byte(strings.Replace(result, "[1,2,3,4,5,6]",invalid,1))))==0 {
			t.Fatalf("accepted %s",invalid)
		}
	}
	f.steps.end(id, wardenDoneRow(result))
	select {
	case got := <-lab.got:
		if len(got) != 6 || got[5].Token!="private-5" || got[0].Seconds!=42 {
			t.Fatalf("bad expansion %v",got)
		}
	case <-time.After(3*time.Second):
		t.Fatal("no decision")
	}
	select {
	case <-f.steps.starts:
		if !strings.Contains(f.steps.stepStarts()[1].Prompt,"job-006") {
			t.Fatal("lost untouched requests")
		}
	case <-time.After(3*time.Second):
		t.Fatal("partial answer stranded remaining requests")
	}
}


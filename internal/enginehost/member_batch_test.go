package enginehost

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

type burstBroker struct {
	*grants.Broker
	offers []grants.MemberOffer
	got    chan []grants.MemberDecision
}

func (b *burstBroker) MemberOffers() []grants.MemberOffer {
	return b.offers
}

func (b *burstBroker) DecideMembers(ctx context.Context, decisions []grants.MemberDecision) error {
	if err := ctx.Err(); err != nil {
		return err
	}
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
			Places:   []grants.MemberPlace{{Machine: "box"}},
			Expected: grants.Expectation{PeakBytes: 123456},
		}
	}
	return offers
}

func TestMemberWardenBurst(t *testing.T) {
	count, calls := storetest.Counting()
	st := openTestStore(t, filepath.Join(t.TempDir(), "orrery.db"), count)
	f := fleetWardenWithStore(t, st, "")
	offers := memberBurst(45)
	for i := range offers {
		r, err := st.ReserveCommand(t.Context(), store.CommandRun{
			Caller: "caller", Action: offers[i].RequestID, State: store.CommandQueued, Created: wardenTestTime(),
			Argv: []string{"check"}, Run: []string{"check"}, Limit: time.Minute,
		})
		if err != nil {
			t.Fatal(err)
		}
		offers[i].RequestID, offers[i].Kind = commandRunID(r.Physical), grants.KindCommand
	}
	lab := &burstBroker{f.broker, offers, make(chan []grants.MemberDecision, 1)}
	f.warden.cfg.Broker = lab
	f.wake(grants.FleetWakeMember)
	id := <-f.steps.starts
	start := f.steps.stepStarts()[0]
	if !strings.Contains(start.Prompt, fmt.Sprintf("request=%q", offers[44].RequestID)) ||
		strings.Count(start.Prompt, "subscribers=1 ") != 45 || len(start.Prompt) > judgeBodyBytes {
		t.Fatal("presentation limit hid the end of a burst that should fit")
	}
	if !strings.Contains(start.Prompt, "part=argv with request or grant") ||
		strings.Contains(start.Prompt, "then part=argv") {
		t.Error("member prompt requires a preliminary board read for a known request")
	}
	const result = `{"status":"done","decisions":[{"rows":[1,2,3,4,5,6],"choice":"wait","place":0,"seconds":42,"reason":"disk busy"}]}`
	if err := validateReturn(start.Schema, []byte(result)); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{"[]", "[1,1]", "[0]", "[46]"} {
		if len(start.ReturnCheck(t.Context(), []byte(strings.Replace(result, "[1,2,3,4,5,6]", invalid, 1)))) == 0 {
			t.Fatalf("accepted %s", invalid)
		}
	}
	f.steps.end(id, wardenDoneRow(result))
	lab.expectWait(t, 0, 6)
	select {
	case id = <-f.steps.starts:
		if !strings.Contains(f.steps.stepStarts()[1].Prompt, fmt.Sprintf("request=%q", offers[6].RequestID)) {
			t.Fatal("lost untouched requests")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("partial answer stranded remaining requests")
	}
	// Finish the second decision. Each untouched request must occur exactly
	// once, with its own token, despite the new row numbers in the second batch.
	rows := make([]string, 39)
	for i := range rows {
		rows[i] = fmt.Sprint(i + 1)
	}
	reply := strings.Replace(result, "1,2,3,4,5,6", strings.Join(rows, ","), 1)
	f.steps.end(id, wardenDoneRow(reply))
	lab.expectWait(t, 6, 39)
	f.warden.Close()
	if calls.Reads("CommandDemands") != 2 || calls.Reads("CommandDemand") != 0 {
		t.Errorf("45 then 39 offers used %d batch and %d individual demand reads",
			calls.Reads("CommandDemands"), calls.Reads("CommandDemand"))
	}
	if n := len(f.steps.stepStarts()); n != 2 || len(lab.offers) != 0 {
		t.Fatalf("45 offers, replies for 6 then 39: %d starts, %d pending", n, len(lab.offers))
	}
}

func (b *burstBroker) expectWait(t *testing.T, first, count int) {
	t.Helper()
	select {
	case got := <-b.got:
		if len(got) != count {
			t.Fatalf("decided %d requests, want %d", len(got), count)
		}
		for i, decision := range got {
			token := fmt.Sprintf("private-%d", first+i)
			if decision.Token != token || decision.Choice != "wait" || decision.Seconds != 42 {
				t.Fatalf("wrong decision for original row %d: %+v", first+i+1, decision)
			}
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("no decision for batch starting at %d", first)
	}
}

func TestMemberWardenIndexBounds(t *testing.T) {
	offers := memberBurst(500)
	for i := range offers {
		offers[i].Expected.PeakBytes += int64(i)
	}
	index, n, err := memberIndex(offers)
	if err != nil || n <= judgeRows || n >= len(offers) || strings.Contains(index, "private-") ||
		strings.Contains(index, offers[n].RequestID) || !strings.Contains(index, offers[n-1].RequestID) {
		t.Fatalf("incomplete page or leaked token: n=%d err=%v", n, err)
	}
	offers[0].Places = append(offers[0].Places, grants.MemberPlace{Machine: "second"})
	for _, result := range []string{
		`{"status":"done","decisions":[{"rows":[1,2],"choice":"approve","place":2,"seconds":0,"reason":"room"}]}`,
		`{"status":"done","decisions":[{"rows":[1],"choice":"approve","place":2,"seconds":0,"reason":"room"},{"rows":[1],"choice":"wait","place":0,"seconds":1,"reason":"busy"}]}`,
	} {
		if d, err := readMembers(offers[:n], []byte(result)); err == nil || len(d) != 0 {
			t.Fatal("accepted a mixed invalid group or duplicated row")
		}
	}
}

func TestMemberOversizeOffer(t *testing.T) {
	t.Parallel()
	offers := memberBurst(2)
	offers[0].Places[0].Machine = strings.Repeat("a", judgeBodyBytes)
	rows, n, err := memberIndex(offers)
	if err != nil || n != 2 || !strings.Contains(rows, "wait or deny") || !strings.Contains(rows, offers[1].RequestID) {
		t.Fatalf("page %d: %v", n, err)
	}
	if _, err := readMembers(
		offers,
		[]byte(`{"status":"done","decisions":[{"rows":[1],"choice":"approve","place":1,"seconds":0,"reason":"room"}]}`),
	); err == nil {
		t.Fatal("approved hidden route")
	}
}

type stalePageBroker struct{ *burstBroker }

func (b stalePageBroker) DecideMembers(ctx context.Context, decisions []grants.MemberDecision) error {
	if err := b.burstBroker.DecideMembers(ctx, decisions); err != nil {
		return err
	}
	if len(b.offers) > 0 {
		return grants.ErrStaleMemberOffer
	}
	return nil
}

func TestMemberWardenFullStalePage(t *testing.T) {
	f := newFleetWardenTest(t, "")
	offers := memberBurst(500)
	_, n, err := memberIndex(offers)
	if err != nil || n == 0 || n >= len(offers) {
		t.Fatalf("need a full page and an untouched row, got %d, %v", n, err)
	}
	lab := stalePageBroker{&burstBroker{f.broker, offers[:n+1], make(chan []grants.MemberDecision, 1)}}
	f.warden.cfg.Broker = lab
	f.wake(grants.FleetWakeMember)
	first := f.nextMemberStep()
	if !strings.Contains(f.prompt(0), offers[n-1].RequestID) || strings.Contains(f.prompt(0), offers[n].RequestID) {
		t.Fatal("unexpected first page")
	}
	rows := make([]string, n)
	for i := range rows {
		rows[i] = fmt.Sprint(i + 1)
	}
	f.steps.end(first, wardenDoneRow(strings.Replace(memberWait, "[1]", "["+strings.Join(rows, ",")+"]", 1)))
	lab.expectWait(t, 0, n)
	next := f.nextMemberStep()
	if !strings.Contains(f.prompt(1), fmt.Sprintf("row 1 request=%q", offers[n].RequestID)) {
		t.Fatal("lost untouched offer behind stale page")
	}
	f.steps.end(next, wardenDoneRow(memberWait))
	lab.expectWait(t, n, 1)
	f.warden.drives.Wait()
	if len(f.steps.stepStarts()) != 2 || len(f.timers.delays) != 0 {
		t.Fatal("stale page caused extra work")
	}
}

func TestMemberWardenRejectedPage(t *testing.T) {
	f := newFleetWardenTest(t, "")
	offers := memberBurst(500)
	_, n, err := memberIndex(offers)
	if err != nil || n == 0 || n >= len(offers) {
		t.Fatalf("need a full page and an untouched row, got %d, %v", n, err)
	}
	lab := &burstBroker{f.broker, offers[:n+1], make(chan []grants.MemberDecision, 1)}
	f.warden.cfg.Broker = lab
	bad := wardenDoneRow(`{"status":"done","decisions":[]}`)
	f.steps.queue(bad)
	f.steps.queue(bad)
	f.steps.queue(wardenDoneRow(memberWait))
	f.wake(grants.FleetWakeMember)
	f.warden.drives.Wait()
	if starts := len(f.steps.stepStarts()); starts != 3 || len(f.timers.delays) != 0 {
		t.Fatalf("untouched row after rejected page: starts=%d timers=%d", starts, len(f.timers.delays))
	}
	if !strings.Contains(f.prompt(2), fmt.Sprintf("row 1 request=%q", offers[n].RequestID)) ||
		strings.Contains(f.prompt(2), "return at least one ruling") {
		t.Fatal("untouched offer inherited the rejected page")
	}
	lab.expectWait(t, n, 1)
}

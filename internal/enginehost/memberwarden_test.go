package enginehost

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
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
	const result = `{"status":"done","decisions":[{"rows":[1],"choice":"approve","place":1,"reason":"idle"}]}`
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
	const result = `{"status":"done","decisions":[{"rows":[1],"choice":"wait","seconds":17,"reason":"busy"}]}`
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

func (f *fleetWardenTest) nextMemberStep() string {
	f.t.Helper()
	select {
	case id := <-f.steps.starts:
		return id
	case delay := <-f.timers.delays:
		f.t.Fatalf("member correction delayed by retry timer %v", delay)
	case <-time.After(3 * time.Second):
		f.t.Fatal("member step never started")
	}
	return ""
}

const memberWait = `{"status":"done","decisions":[{"rows":[1],"choice":"wait","seconds":42,"reason":"busy"}]}`

func TestMemberWardenCorrectsInvalidAnswer(t *testing.T) {
	for _, end := range []string{stepLoopEndDone, stepLoopEndChecksFailed} {
		t.Run(end, func(t *testing.T) {
			f := newFleetWardenTest(t, "")
			lab := &burstBroker{f.broker, memberBurst(1), make(chan []grants.MemberDecision, 1)}
			f.warden.cfg.Broker = lab
			f.wake(grants.FleetWakeMember)
			first := f.nextMemberStep()
			const invalid = `{"status":"done","decisions":[]}`
			bad := f.steps.stepStarts()[0].ReturnCheck(t.Context(), []byte(invalid))
			if len(bad) != 1 {
				t.Fatalf("expected empty answer rejection, got %v", bad)
			}
			row := wardenDoneRow(invalid)
			row.End = end
			if end == stepLoopEndChecksFailed {
				row.Checks = []store.StepCheck{{Name: stepLoopReturnName, Detail: bad[0]}}
			}
			f.steps.end(first, row)
			next := f.nextMemberStep()
			start := f.steps.stepStarts()[1]
			if next == first || !strings.Contains(start.Prompt, bad[0]) || !start.ReadOnly ||
				len(start.ReturnCheck(t.Context(), []byte(invalid))) == 0 || len(lab.got) != 0 {
				t.Fatal("next step lost the rejection or bypassed validation")
			}
			f.steps.end(next, wardenDoneRow(memberWait))
			lab.expectWait(t, 0, 1)
		})
	}
}

type rejectingMemberBroker struct{ *burstBroker }

func (b rejectingMemberBroker) DecideMembers(ctx context.Context, decisions []grants.MemberDecision) error {
	if decisions[0].Choice == "local_fast" {
		// Only the second row remains live after a partial application.
		b.offers = b.offers[len(decisions)-1:]
		return &grants.InvalidMemberDecisionError{Index: 0, Cause: "remote-only request cannot run locally"}
	}
	return b.burstBroker.DecideMembers(ctx, decisions)
}

func TestMemberWardenBrokerRejection(t *testing.T) {
	f := newFleetWardenTest(t, "")
	lab := rejectingMemberBroker{&burstBroker{f.broker, memberBurst(2), make(chan []grants.MemberDecision, 1)}}
	f.warden.cfg.Broker = lab
	f.wake(grants.FleetWakeMember)
	const invalid = `{"status":"done","decisions":[{"rows":[2,1],"choice":"local_fast","place":1,"reason":"tiny"}]}`
	first := f.nextMemberStep()
	if failures := f.steps.stepStarts()[0].ReturnCheck(t.Context(), []byte(invalid)); len(failures) > 0 {
		t.Fatal(failures)
	}
	f.steps.end(first, wardenDoneRow(invalid))
	next := f.nextMemberStep()
	prompt := f.prompt(1)
	if !strings.Contains(prompt, "rejected local_fast place 1 (remote-only request cannot run locally)") ||
		!strings.Contains(prompt, `row 1 request="job-001"`) ||
		strings.Contains(prompt, "private-") ||
		strings.Contains(prompt, "job-000") ||
		len(prompt) > judgeBodyBytes {
		t.Fatal("missing bounded correction for the remaining offer or exposed stale/private data")
	}
	// Repeating the rejected choice on the renumbered page must not
	// trigger the same correction again.
	f.steps.queue(wardenDoneRow(memberWait))
	f.steps.end(next, wardenDoneRow(strings.Replace(invalid, "[2,1]", "[1]", 1)))
	f.warden.drives.Wait()
	if len(f.steps.stepStarts()) != 2 || len(f.timers.delays) != 0 || len(lab.got) != 0 {
		t.Fatal("broker rejection repeated the same correction on the renumbered page")
	}
	f.wake(grants.FleetWakeMember)
	f.nextMemberStep()
	if !strings.Contains(f.prompt(2), "remote-only request") {
		t.Fatal("fresh wake lost correction for remaining token")
	}
	lab.expectWait(t, 1, 1)
}

func TestMemberWardenRepeatedRejection(t *testing.T) {
	ctx := t.Context()
	cmd := newCommandFixture(t, nil, "")
	fixture, broker := proofWithBroker(t, grants.Config{
		Store: cmd.st, Hosts: map[string]grants.HostProcesses{commandHostName: nil}, MemberAdmission: true,
	})
	cmd.runs.cfg.Pools = broker
	cmd.runs.cfg.Environ = fixture.executor.Captures.captures.environ
	f := fleetWardenWithStore(t, cmd.st, "")
	f.warden.cfg.Broker = broker
	argv := []string{"/bin/true"}
	run := cmd.add(argv, argv, t.TempDir(), "")
	done := cmd.launchAsync(run)
	if ev := cmd.next().ev; ev.Queued == nil || ev.Queued.Reason != string(grants.WaitWarden) {
		t.Fatalf("initial queue event %+v", ev)
	}
	id := commandRunID(run.ID)
	defer func() {
		if err := cmd.runs.Stop(ctx, id, "withdraw"); err != nil {
			t.Error(err)
		}
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	bad := wardenDoneRow(`{"status":"done","decisions":[]}`)
	f.steps.queue(bad)
	f.steps.queue(bad)
	f.steps.queue(wardenDoneRow(memberWait))
	broker.OnFleetWake(func(w grants.FleetWake) { f.warden.Wake(ctx, w) })
	f.nextMemberStep()
	f.nextMemberStep()
	f.warden.drives.Wait()

	offers := broker.MemberOffers()
	if len(offers) != 1 || cmd.stored(run).State != store.CommandQueued || len(f.steps.stepStarts()) != 2 ||
		len(f.timers.delays) != 0 || len(f.owner.told()) != 0 {
		t.Fatal("rejection changed the request, started more work or notified the owner")
	}
	const want = "return at least one ruling"
	watch := stepRun{stepRunConfig: stepRunConfig{id: run.Caller, store: cmd.st, pools: broker}}
	clock := watch.liveCommandClocks(ctx, time.Now())
	if !strings.Contains(clock, want) || strings.Contains(clock, offers[0].Token) {
		t.Errorf("caller monitor after rejected correction: %q", clock)
	}
	service := &commandService{runs: cmd.runs}
	result, err := service.ReadCommand(ctx, commandRead(id, run.Caller, false))
	if err != nil || result.Msg.State != store.CommandQueued || !strings.Contains(result.Msg.Reason, want) {
		t.Errorf("queued command_result: %v, %v", result, err)
	}
	reads := MachineReads{Store: cmd.st, Broker: broker, Now: commandTestTime}
	board, err := reads.SignalAccess(cmd.st).
		Board(ctx, SignalScope{Session: "warden", Fleet: true}, &v1.WardenBoardRequest{Request: offers[0].RequestID})
	if err != nil || len(board.GetEntries()) != 1 {
		t.Fatalf("Warden board: %v, %v", board, err)
	}
	reason := board.Entries[0].Reason
	if !strings.Contains(reason, want) || strings.Contains(reason, offers[0].Token) {
		t.Errorf("Warden board after rejected correction: %q", reason)
	}
	t.Logf("starts=2 timers=0 caller=%q board=%q", clock, reason)
}

func TestMemberWardenAlternatingRejections(t *testing.T) {
	f := newFleetWardenTest(t, "")
	lab := &burstBroker{f.broker, memberBurst(1), make(chan []grants.MemberDecision, 1)}
	f.warden.cfg.Broker = lab
	empty := wardenDoneRow(`{"status":"done","decisions":[]}`)
	unknown := wardenDoneRow(strings.Replace(memberWait, "[1]", "[9]", 1))
	for _, row := range []store.StepRow{empty, unknown, empty, unknown, wardenDoneRow(memberWait)} {
		f.steps.queue(row)
	}
	f.wake(grants.FleetWakeMember)
	f.warden.drives.Wait()
	if n := len(f.steps.stepStarts()); n != 2 || len(f.timers.delays) != 0 || len(lab.got) != 0 {
		t.Fatalf("alternating rejections: starts=%d timers=%d decisions=%d", n, len(f.timers.delays), len(lab.got))
	}
	if !strings.Contains(f.prompt(1), "return at least one ruling") {
		t.Fatal("missing correction")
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
			`{"status":"done","decisions":[{"rows":[1],"choice":"` + choice + `","place":1,"reason":"local"}]}`,
		)
		if err := validateReturn(memberSchema(o), body); err != nil {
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
				`{"status":"done","decisions":[{"rows":[1],"choice":"local_fast","place":1,"reason":"tiny"}]}`,
			),
		)
	case <-time.After(time.Second):
		t.Fatal("capacity review blocked admission")
	}
}

func TestMemberWardenCorrectionInterrupted(t *testing.T) {
	f := newFleetWardenTest(t, "")
	lab := &burstBroker{f.broker, memberBurst(1), make(chan []grants.MemberDecision, 1)}
	f.warden.cfg.Broker = lab
	f.wake(grants.FleetWakeMember)
	row := store.StepRow{End: stepLoopEndChecksFailed, Checks: []store.StepCheck{
		{Round: 1, Name: stepLoopReturnName, Detail: "earlier failure"},
		{Round: 2, Name: stepLoopSchemaName, Detail: strings.Repeat("private-", judgeBodyBytes)},
	}}
	f.steps.end(f.nextMemberStep(), row)
	correction := f.nextMemberStep()
	prompt := f.prompt(1)
	if !strings.Contains(prompt, "member decision schema") || strings.Contains(prompt, "earlier failure") ||
		strings.Contains(prompt, "private-") || len(prompt) > judgeBodyBytes {
		t.Fatal("unsafe or unrelated schema feedback")
	}
	row.End, row.Result = "interrupted", memberWait
	f.steps.end(correction, row)
	select {
	case delay := <-f.timers.delays:
		if delay != evidenceSubscribeRetry {
			t.Fatalf("interruption delay %v", delay)
		}
	case <-lab.got:
		t.Fatal("applied interrupted correction")
	case <-f.steps.starts:
		t.Fatal("treated interruption as a rejection")
	case <-time.After(3 * time.Second):
		t.Fatal("lost interruption retry")
	}
	// Same request, replacement token. The previous answer no longer applies.
	lab.offers[0].Token = "private-1"
	(<-f.timers.fires) <- wardenTestTime()
	next := f.nextMemberStep()
	if strings.Contains(f.prompt(2), "member decision schema") {
		t.Fatal("replacement offer inherited correction")
	}
	f.steps.end(next, wardenDoneRow(memberWait))
	lab.expectWait(t, 1, 1)
}

func TestMemberScopedFields(t *testing.T) {
	offers := (&memberLab{}).MemberOffers()
	offers[0].Places[0].AfterGrant = "busy"
	for _, group := range []string{
		`"choice":"deny"`,
		`"choice":"approve","place":1`,
		`"choice":"wait","seconds":30`,
		`"choice":"after_release","place":1,"seconds":30`,
	} {
		raw := []byte(`{"status":"done","decisions":[{"rows":[1],"reason":"pressure",` + group + `}]}`)
		if err := validateReturn(memberSchema(offers), raw); err != nil {
			t.Error(group, err)
		}
		if _, err := readMembers(offers, raw); err != nil {
			t.Error(group, err)
		}
	}
	for _, group := range []string{
		`"choice":"deny","seconds":0`,
		`"choice":"approve","place":1,"seconds":0`,
		`"choice":"wait","place":0,"seconds":30`,
		`"choice":"after_release","place":1`,
	} {
		raw := []byte(`{"status":"done","decisions":[{"rows":[1],"reason":"pressure",` + group + `}]}`)
		if _, err := readMembers(offers, raw); err == nil {
			t.Error("accepted", group)
		}
	}
}

const storedMemberOffer = `{"type":"object","additionalProperties":false,"required":["status","decisions"],"properties":{
"status":{"type":"string","enum":["done"]},"decisions":{"type":"array","items":{"type":"object","additionalProperties":false,
"required":["rows","choice","place","reason","seconds"],"properties":{
"rows":{"type":"array","items":{"type":"integer"}},"choice":{"type":"string","enum":["approve","deny","wait","local_fast","local_required","pack","after_release","local_series"]},
"place":{"type":"integer"},"reason":{"type":"string"},"seconds":{"type":"integer"}}}}}}`

func TestMemberWardenStoredOffer(t *testing.T) {
	lab := &memberLab{got: make(chan []grants.MemberDecision, 1)}
	warden := NewFleetWarden(FleetWardenConfig{})
	defer warden.Close()
	in := FleetWardenPromptInput{Members: lab.MemberOffers(), memberTotal: 1}
	row := wardenDoneRow(
		`{"status":"done","decisions":[{"rows":[1],"choice":"approve","place":1,"reason":"idle","seconds":0}]}`,
	)
	row.Schema = storedMemberOffer
	if err := warden.applyMemberAnswer(t.Context(), memberPass{memberBroker: lab}, in, row); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-lab.got:
		want := grants.MemberDecision{Token: in.Members[0].Token, Choice: "approve", Place: 1, Reason: "idle"}
		if len(got) != 1 || got[0] != want {
			t.Fatalf("broker received %+v, want %+v", got, want)
		}
	default:
		t.Fatalf("stored ruling rejected: %s", warden.memberCorrection(in.Members))
	}
}

func TestMemberStoredOfferLimits(t *testing.T) {
	offers := (&memberLab{}).MemberOffers()
	offers[0].Kind = grants.KindCommand
	offers[0].LimitSeconds = 60
	offers[0].Series = [][]string{{"test", "first"}, {"build", "pkg"}}
	series := strings.Replace(localSeriesAnswer, `"seconds"`, `"place":1,"seconds"`, 1)
	wait := strings.Replace(memberWait, `"seconds"`, `"place":0,"seconds"`, 1)
	for _, raw := range []string{series, wait} {
		if _, err := readMemberOffer(offers, storedMemberOffer, []byte(raw)); err != nil {
			t.Error(raw, err)
		}
		if _, err := readMemberOffer(offers, memberSchema(offers), []byte(raw)); err == nil {
			t.Error("current offer accepted placeholders", raw)
		}
	}
	for _, raw := range []string{
		localSeriesAnswer, memberWait,
		strings.Replace(wait, `"place":0`, `"place":1`, 1),
		strings.Replace(series, `"place":1`, `"place":0`, 1),
	} {
		if _, err := readMemberOffer(offers, storedMemberOffer, []byte(raw)); err == nil {
			t.Error("accepted", raw)
		}
	}
	offers[0].Places[0].Runner = "remote"
	if _, err := readMemberOffer(offers, storedMemberOffer, []byte(series)); err == nil {
		t.Error("allowed a remote local series")
	}
}

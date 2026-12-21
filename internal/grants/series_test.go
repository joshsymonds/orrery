package grants

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

type seriesLab struct {
	*Broker
	hosts  *admitHosts
	timers *retryTimers
	ends   <-chan struct{}
	req    Request
}

func newSeriesLab(t *testing.T) *seriesLab {
	t.Helper()
	s := openStore(t)
	hosts := newAdmitHosts()
	state := admitState(admitMemory, 0)
	state.CPUs = 4
	hosts.set(testHost, state)
	timers := &retryTimers{}
	b, ends := admitBroker(t, s, hosts, timers, map[string]HostProcesses{testHost: nil})
	b.host = "controller"
	b.memberAdmission = true
	b.expect = nil
	b.OnFleetWake(func(FleetWake) {})
	writer := store.StepAdd{
		ID:        "s1",
		Role:      "implementer",
		Agent:     "engineer",
		Host:      testHost,
		Workspace: "/src",
		Epic:      "e1",
		Task:      "T1",
	}
	if err := s.ApplyEngine(t.Context(), []store.EngineOp{writer}, fixedNow()); err != nil {
		t.Fatal(err)
	}
	step, err := s.Step(t.Context(), writer.ID)
	if err != nil {
		t.Fatal(err)
	}
	req := fromHost("project", awakePool(t, "gate", 1, "m"), testHost)
	req.Kind, req.Epic, req.Repository, req.Workspace, req.Limit = KindCommand, writer.Epic, writer.Workspace, writer.Workspace, time.Minute
	req.Submitted = &fleetv1.FleetDimensions{
		CpuCores:  proto.Float64(2),
		RamBytes:  proto.Int64(500),
		GpuCount:  proto.Int64(0),
		VramBytes: proto.Int64(0),
	}
	req.Provenance = &fleetv1.FleetProvenance{
		Session:     writer.ID,
		Role:        writer.Agent,
		Project:     "repo",
		Environment: "env",
	}
	req.Writer = step.CommandWriter()
	return &seriesLab{Broker: b, hosts: hosts, timers: timers, ends: ends, req: req}
}

func (l *seriesLab) submit(t *testing.T, q Request) (*call, context.CancelFunc, int64) {
	t.Helper()
	c, cancel, id := l.queueCommand(t, q)
	awaitQuiet(l.Broker, l.ends)
	return c, cancel, id
}

func (l *seriesLab) recordCommand(t *testing.T, q Request) int64 {
	t.Helper()
	id, err := l.store.AddCommandRun(
		t.Context(),
		store.CommandRun{
			Caller:     q.Provenance.Session,
			State:      store.CommandQueued,
			Host:       q.Host,
			Dir:        q.Workspace,
			Repository: q.Repository,
			Argv:       q.Command,
			Run:        q.Command,
			Limit:      q.Limit,
			Created:    fixedNow(),
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (l *seriesLab) queueCommand(t *testing.T, q Request) (*call, context.CancelFunc, int64) {
	t.Helper()
	id := l.recordCommand(t, q)
	q.Ref = fmt.Sprintf("c%d", id)
	q.SignalID = q.Ref
	q.Provenance = proto.CloneOf(q.Provenance)
	q.Provenance.Workload = q.Ref
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	c := start(ctx, l.Broker, q)
	if e := c.next(t); e.Position != 1 {
		t.Fatalf("queue: %+v", e)
	}
	return c, cancel, id
}

func (l *seriesLab) run(t *testing.T, q Request, end string) string {
	t.Helper()
	c, cancel, id := l.submit(t, q)
	offers := l.MemberOffers()
	if len(q.Related) > 0 {
		if len(offers) != 1 || len(offers[0].Series) != len(q.Related)+1 {
			t.Fatal(offers)
		}
		d := MemberDecision{
			Token:   offers[0].Token,
			Choice:  "local_series",
			Place:   1,
			Seconds: 120,
			Reason:  "test and build",
		}
		if err := l.DecideMembers(t.Context(), []MemberDecision{d}); err != nil {
			t.Fatal(err)
		}
		awaitQuiet(l.Broker, l.ends)
	} else if len(offers) != 0 {
		t.Fatalf("command %q required another Warden ruling", q.Command)
	}
	rows := storedGrants(t, l.store)
	if len(rows) != 1 || !slices.Equal(rows[0].Command, q.Command) {
		t.Fatalf("command %q grants %+v", q.Command, rows)
	}
	g := c.next(t).Grant
	if g == nil || g.ID != rows[0].ID || g.Placed.Runner != "" || len(g.Members) != 1 || g.Members[0].Host != testHost {
		t.Fatalf("wrong grant %+v", g)
	}
	if err := l.store.RecordCommandLaunch(t.Context(), id, q.Host, g.ID, "holder", fixedNow()); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := c.finish(t); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := l.store.RecordCommandEnd(t.Context(), id, store.CommandEnd{State: end, Ended: fixedNow()}); err != nil {
		t.Fatal(err)
	}
	return g.ID
}

func (l *seriesLab) first(t *testing.T, end string) string {
	t.Helper()
	q := l.req
	q.Command = []string{"test", "red"}
	q.Related = [][]string{{"test", "green"}, {"build", "package"}}
	l.req.Command = q.Related[0]
	return l.run(t, q, end)
}

func (l *seriesLab) needsReview(t *testing.T) {
	t.Helper()
	offers := l.MemberOffers()
	if len(offers) != 1 || len(storedGrants(t, l.store)) != 0 {
		t.Fatalf("expected new Warden offer, got %+v", offers)
	}
	d := MemberDecision{Token: offers[0].Token, Choice: "local_series", Place: 1, Seconds: 120, Reason: "not declared"}
	if err := l.DecideMembers(t.Context(), []MemberDecision{d}); err == nil {
		t.Fatal("expanded a decision")
	}
}

func TestMemberCommandSeries(t *testing.T) {
	l := newSeriesLab(t)
	first := l.first(t, "exited")
	second := l.run(t, l.req, "exited")
	l.req.Command = []string{"build", "package"}
	third := l.run(t, l.req, "exited")
	if first == second || third == first || second == third || l.hosts.ownReads() < 3 {
		t.Fatal("reused a grant or skipped fresh samples")
	}
	l.submit(t, l.req)
	l.needsReview(t)
}

func TestSeriesRevocation(t *testing.T) {
	for _, why := range []string{"stopped", "expired", "held", "writer ended", "writer held", "pressure"} {
		t.Run(why, func(t *testing.T) {
			l := newSeriesLab(t)
			end := "exited"
			if why == "stopped" {
				end = why
			}
			l.first(t, end)
			ctx := t.Context()
			switch why {
			case "expired":
				l.timers.fireAfter(t, 120*time.Second)
			case "held":
				if err := l.Hold(ctx, testHost, "m"); err != nil {
					t.Fatal(err)
				}
				if err := l.Free(ctx, testHost, "m"); err != nil {
					t.Fatal(err)
				}
			case "writer ended", "writer held", "pressure":
				l.hosts.update(func(h *HostState) { h.MemAvailable = 1 })
			}
			l.submit(t, l.req)
			if why == "writer ended" || why == "writer held" || why == "pressure" {
				if len(storedGrants(t, l.store)) != 0 || len(l.MemberOffers()) != 0 {
					t.Fatal("skipped fresh fit check")
				}
			}
			switch why {
			case "pressure":
				l.timers.fireAfter(t, 120*time.Second)
			case "writer ended", "writer held":
				var change store.EngineOp = store.StepEnd{ID: l.req.Writer.Step, End: "done"}
				if why == "writer held" {
					change = store.StepLoop{ID: l.req.Writer.Step, Held: true, Stage: store.StepStageHeld}
				}
				if err := l.store.ApplyEngine(ctx, []store.EngineOp{change}, fixedNow()); err != nil {
					t.Fatal(err)
				}
				l.hosts.update(func(h *HostState) { h.MemAvailable = admitMemory })
				l.timers.fireAfter(t, sampleInterval)
				awaitQuiet(l.Broker, l.ends)
			}
			l.needsReview(t)
		})
	}
}

func TestSeriesScope(t *testing.T) {
	l := newSeriesLab(t)
	for _, tc := range []struct {
		name   string
		change func(*Request)
	}{
		{"other writer", func(q *Request) { q.Provenance.Session = "other"; q.Writer.Step = "other" }},
		{"changed argv", func(q *Request) { q.Command = []string{"test", "different"} }},
		{"new turn", func(q *Request) { q.Writer.Round++ }},
		{"other worktree", func(q *Request) { q.Workspace = "/elsewhere" }},
		{"other environment", func(q *Request) { q.Provenance.Environment = "other" }},
		{"different limit", func(q *Request) { q.Limit += time.Second }},
		{"increased estimate", func(q *Request) { q.Submitted.RamBytes = proto.Int64(800) }},
		{"unknown GPU", func(q *Request) { q.Submitted.GpuCount = nil }},
		{"unknown estimate", func(q *Request) { q.Submitted = nil }},
		{"higher measured demand", func(q *Request) { q.Starting = Requirement{MemBytes: 800} }},
		{"other pool", func(q *Request) { q.Pools[0].Members = []string{"different"} }},
		{"new runner", func(q *Request) { q.Routes = []Route{{Runner: "new"}} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l.first(t, "exited")
			q := l.req
			q.Provenance = proto.CloneOf(q.Provenance)
			q.Submitted = proto.CloneOf(q.Submitted)
			q.Pools = slices.Clone(q.Pools)
			tc.change(&q)
			c, cancel, id := l.submit(t, q)
			l.needsReview(t)
			cancel()
			c.finish(t)
			if err := l.store.RecordCommandEnd(
				t.Context(),
				id,
				store.CommandEnd{State: "stopped", Ended: fixedNow()},
			); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSeriesRestart(t *testing.T) {
	l := newSeriesLab(t)
	l.first(t, "exited")
	l.Close()
	l.Broker, l.ends = admitBroker(t, l.store, l.hosts, l.timers, map[string]HostProcesses{testHost: nil})
	l.host = "controller"
	l.expect = nil
	l.memberAdmission = true
	l.OnFleetWake(func(FleetWake) {})
	l.submit(t, l.req)
	l.needsReview(t)
}

func TestSeriesNeedsExplicitRuling(t *testing.T) {
	l := newSeriesLab(t)
	q := l.req
	q.Command = []string{"test", "red"}
	q.Related = [][]string{{"test", "green"}}
	c, cancel, id := l.submit(t, q)
	offers := l.MemberOffers()
	if len(offers) != 1 || len(offers[0].Series) != 2 {
		t.Fatal(offers)
	}
	// Display data must not be able to alter the proposal.
	offers[0].Series[1][1] = "another"
	if l.MemberOffers()[0].Series[1][1] != "green" {
		t.Fatal("mutable declaration")
	}
	d := MemberDecision{Token: offers[0].Token, Choice: "approve", Place: 1, Reason: "only the current run"}
	if err := l.DecideMembers(t.Context(), []MemberDecision{d}); err != nil {
		t.Fatal(err)
	}
	awaitQuiet(l.Broker, l.ends)
	g := c.next(t).Grant
	if g == nil {
		t.Fatal("no grant")
	}
	if err := l.store.RecordCommandLaunch(t.Context(), id, q.Host, g.ID, "holder", fixedNow()); err != nil {
		t.Fatal(err)
	}
	cancel()
	c.finish(t)
	if err := l.store.RecordCommandEnd(
		t.Context(),
		id,
		store.CommandEnd{State: "exited", Ended: fixedNow()},
	); err != nil {
		t.Fatal(err)
	}
	l.req.Command = q.Related[0]
	l.submit(t, l.req)
	l.needsReview(t)
}

func TestSeriesOfferVisibility(t *testing.T) {
	l := newSeriesLab(t)
	if err := l.Hold(t.Context(), testHost, "other"); err != nil {
		t.Fatal(err)
	}
	q := l.req
	q.Command = []string{"test", "red"}
	q.Related = [][]string{{"test", "green"}}
	l.submit(t, q)
	offers := l.MemberOffers()
	if len(offers) != 1 || len(offers[0].Series) != 0 {
		t.Fatalf("expected an individual offer while held, got %+v", offers)
	}
	if err := l.Free(t.Context(), testHost, "other"); err != nil {
		t.Fatal(err)
	}
	d := MemberDecision{Token: offers[0].Token, Choice: memberSeries, Place: 1, Seconds: 120, Reason: "not shown"}
	var invalid *InvalidMemberDecisionError
	if err := l.DecideMembers(t.Context(), []MemberDecision{d}); !errors.As(err, &invalid) {
		t.Fatalf("unseen series decision returned %v", err)
	}
	l.needsReview(t)
}

func TestSeriesOtherWork(t *testing.T) {
	l := newSeriesLab(t)
	l.first(t, "exited")
	// Proof work does not create a writer command row.
	q := l.req
	q.Kind = KindNodeCheck
	q.Command = []string{"proof"}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	proof := start(ctx, l.Broker, q)
	if e := proof.next(t); e.Position != 1 {
		t.Fatal(e)
	}
	awaitQuiet(l.Broker, l.ends)
	l.needsReview(t)
	cancel()
	proof.finish(t)
	l.submit(t, l.req)
	l.needsReview(t)
}

func TestSeriesOpenCommand(t *testing.T) {
	l := newSeriesLab(t)
	q := l.req
	q.Command = []string{"test", "other"}
	l.recordCommand(t, q)
	q.Command = []string{"test", "red"}
	q.Related = [][]string{{"test", "green"}}
	l.submit(t, q)
	if offers := l.MemberOffers(); len(offers) != 1 || len(offers[0].Series) != 0 {
		t.Fatalf("offered a series alongside another open command: %+v", offers)
	}
	l.needsReview(t)
}

func TestSeriesWriterClock(t *testing.T) {
	l := newSeriesLab(t)
	l.req.Writer.Since = l.req.Writer.Since.In(time.FixedZone("writer", -8*60*60))
	l.first(t, "exited")
	l.req.Writer.Since = l.req.Writer.Since.UTC()
	l.run(t, l.req, "exited")
}

func TestSeriesFreshSample(t *testing.T) {
	l := newSeriesLab(t)
	l.first(t, "exited")
	// Both reads have the same timestamp on this clock. Only the one
	// begun after the command queued can authorize its grant.
	reads := make(chan chan struct{})
	done := make(chan struct{})
	defer close(done)
	l.mu.Lock()
	l.sampleHost = func(ctx context.Context, host string) (HostState, error) {
		release := make(chan struct{})
		select {
		case reads <- release:
		case <-done:
			return HostState{}, context.Canceled
		}
		select {
		case <-release:
			return l.hosts.sample(ctx, host)
		case <-done:
			return HostState{}, context.Canceled
		}
	}
	l.startSamplesLocked(t.Context(), []string{testHost})
	l.mu.Unlock()
	earlier := <-reads
	c, _, _ := l.queueCommand(t, l.req)
	if got := l.Status().Pools[0].Waiters[0].Reason; got != WaitFreshReading {
		t.Errorf("series waiting for sample reported %q", got)
	}
	close(earlier)
	select {
	case event := <-c.events:
		t.Fatalf("accepted read already in flight: %+v", event)
	case fresh := <-reads:
		if len(storedGrants(t, l.store)) != 0 || len(l.MemberOffers()) != 0 {
			t.Fatal("premature grant or review")
		}
		close(fresh)
	}
	awaitQuiet(l.Broker, l.ends)
	if len(storedGrants(t, l.store)) != 1 || c.next(t).Grant == nil {
		t.Fatal("no grant after fresh reading")
	}
}

func TestSeriesPredecessor(t *testing.T) {
	for _, tc := range []struct {
		name, machine, end string
	}{
		{"open", testHost, ""},
		{"intervening", testHost, "exited"},
		{"stopped", testHost, "stopped"},
		{"limit", testHost, "limit"},
		{"other machine", "other", "exited"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := newSeriesLab(t)
			l.req.Command = []string{"test"}
			ctx := t.Context()
			previous := l.recordCommand(t, l.req)
			if err := l.store.RecordCommandLaunch(
				ctx,
				previous,
				tc.machine,
				"grant",
				"holder",
				fixedNow(),
			); err != nil {
				t.Fatal(err)
			}
			if tc.end != "" {
				end := store.CommandEnd{State: tc.end, Ended: fixedNow()}
				if err := l.store.RecordCommandEnd(ctx, previous, end); err != nil {
					t.Fatal(err)
				}
			}
			current := l.recordCommand(t, l.req)
			admission := store.WriterAdmission{
				Writer: l.req.Writer, Previous: fmt.Sprintf("c%d", previous), Request: fmt.Sprintf("c%d", current),
				Expires: fixedNow().Add(time.Minute),
			}
			if tc.name == "intervening" {
				admission.Previous = "c0"
			}
			err := l.store.AddWriterGrant(ctx, store.GrantRow{ID: "next"}, admission, fixedNow)
			if !errors.Is(err, store.ErrWriterChanged) || len(storedGrants(t, l.store)) != 0 {
				t.Fatalf("grant after %s: %v", tc.name, err)
			}
		})
	}
}

func TestSeriesUnread(t *testing.T) {
	l := newSeriesLab(t)
	l.first(t, "exited")
	l.hosts.dropOwn()
	l.submit(t, l.req)
	l.needsReview(t)
}

package enginehost

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/testreport"
)

var errCheckpointRefused = errors.New("checkpoint refused")

// reviewedLedger orders the reviewed events of one attempt and records what the store was asked to checkpoint. Checkpoint
// can be held: it closes reached and waits for release, so a test sees the attempt while its checkpoint is not yet durable.
type reviewedLedger struct {
	mu          sync.Mutex
	events      []string
	checkpoints int
	placement   ReviewedPlacement
	refuse      error
	compareErr  error
	// durable, when set, is the selector the store recorded. Reopen returns it, so a claim that differs from it is refused.
	durable *ReviewedSelector
	hold    bool
	reached chan struct{}
	release chan struct{}
}

func newReviewedLedger() *reviewedLedger {
	return &reviewedLedger{reached: make(chan struct{}), release: make(chan struct{})}
}

func (l *reviewedLedger) note(event string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, event)
}

func (l *reviewedLedger) order() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.events)
}

func (l *reviewedLedger) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = nil
}

// ports returns complete callbacks that record into the ledger. Open reopens an identical reservation.
func (l *reviewedLedger) ports() ReviewedPorts {
	return ReviewedPorts{
		Reopen: func(_ context.Context, sel ReviewedSelector) (ReviewedReservation, error) {
			if l.durable != nil {
				return ReviewedReservation{
					Selector: *l.durable, Source: l.durable.Identity.Reviewed, Outputs: reviewedOutputs(),
				}, nil
			}
			return ReviewedReservation{Selector: sel, Source: sel.Identity.Reviewed, Outputs: reviewedOutputs()}, nil
		},
		Compare: func(_ context.Context, _ ReviewedSelector, _ ReviewedPlacement) error {
			l.note("compare")
			return l.compareErr
		},
		Checkpoint: func(_ context.Context, g ReviewedGrant) error {
			l.note("checkpoint")
			l.mu.Lock()
			l.checkpoints++
			l.placement = g.Placement
			l.mu.Unlock()
			if l.hold {
				close(l.reached)
				<-l.release
			}
			return l.refuse
		},
		VerifyReclaim: func(context.Context, ReviewedSelector, ReviewedPlacement) error { l.note("reclaim"); return nil },
		Bind: func(_ context.Context, c ReviewedCommit) error {
			_, err := reviewedBinding(c.Selector, c.Imported)
			return err
		},
		Consume: func(context.Context, ReviewedCommit) error { l.note("consume"); return nil },
	}
}

// instrument records each grant start and each execution into the same ordered ledger the checkpoint writes to.
func (l *reviewedLedger) instrument(x *dispatchFixture) {
	check := x.work.Reservation.Check
	x.work.Reservation.Check = func(ctx context.Context, use fleet.Use) error {
		l.note("start")
		return check(ctx, use)
	}
	observe := x.observe
	x.observe = func(ctx context.Context, o ft.Observer) error {
		l.note("execute")
		if observe != nil {
			return observe(ctx, o)
		}
		return nil
	}
}

// reviewedSelectorFor is the selector of x's occurrence: the request, generation and approved argv the attempt runs.
func reviewedSelectorFor(x *dispatchFixture) ReviewedSelector {
	return ReviewedSelector{
		Identity: ReviewedIdentity{
			Work: "work", Generation: 1, Request: "request", Capture: "capture", Manifest: "manifest",
			Selection: "selection", Arrival: "arrival", Reviewed: reviewedSourceRevision, Environment: "environment",
		},
		Launch: ReviewedLaunch{Candidate: reviewedCandidate, Argv: slices.Clone(x.work.Binding.Argv), Launch: "launch"},
	}
}

// authorize installs the ledger's complete ports on x and reopens sel, so the selector carries authority. The occurrence's
// fresh provenance and the Site's approved binding for sel are installed as the dispatch fixture installs them, so a
// reviewed run reaches its checkpoint and the ledger's ordering is what the test observes.
func authorize(t *testing.T, x *dispatchFixture, l *reviewedLedger, sel ReviewedSelector) *ReviewedSelector {
	t.Helper()
	x.dispatch.ports.Reviewed = l.ports()
	got, err := x.dispatch.ports.Reviewed.Open(t.Context(), sel)
	if err != nil {
		t.Fatalf("reopen reviewed selector: %v", err)
	}
	permitReviewed(castTo[*dispatchSite](t, x.dispatch.ports.Site), reviewedBindingFor(x, got, got.reservation.Outputs))
	castTo[*dispatchWork](t, x.dispatch.ports.Work).source.reviewed = &got
	return &got
}

// countingTransport counts the managed transport's entries, forwarding each to the real executor.
type countingTransport struct {
	FleetTransport
	mu    sync.Mutex
	runs  int
	reads int
}

func (c *countingTransport) Run(ctx context.Context, run FleetRun) (ft.Committed, error) {
	c.mu.Lock()
	c.runs++
	c.mu.Unlock()
	return c.FleetTransport.Run(ctx, run)
}

// bindReviewed forwards the verified return's binding, so the wrapped transport binds it as the executor would.
func (c *countingTransport) bindReviewed(ctx context.Context, sel ReviewedSelector, imported ReviewedImported) error {
	binder, ok := c.FleetTransport.(reviewedBinder)
	if !ok {
		return ErrReviewedAuthority
	}
	return binder.bindReviewed(ctx, sel, imported)
}

// resumeReviewed forwards the reattached comparison, so the wrapped transport admits it as the executor would.
func (c *countingTransport) resumeReviewed(
	ctx context.Context, sel ReviewedSelector, use fleet.Use, argv []string,
) error {
	resumer, ok := c.FleetTransport.(reviewedResumer)
	if !ok {
		return ErrReviewedAuthority
	}
	return resumer.resumeReviewed(ctx, sel, use, argv)
}

func (c *countingTransport) Readopt(ctx context.Context, use fleet.Use, out ft.Observer) (ft.Committed, error) {
	c.mu.Lock()
	c.reads++
	c.mu.Unlock()
	return c.FleetTransport.Readopt(ctx, use, out)
}

// gateProbe is a real gate course over x's occurrence. Its managed transport is transport, and its host counts launches.
type gateProbe struct {
	ingress *FleetIngress
	host    *managedHost
	run     gateRun
	req     grants.Request
}

func newGateProbe(t *testing.T, x *dispatchFixture, transport FleetTransport, sel *ReviewedSelector) gateProbe {
	t.Helper()
	use := x.work.Reservation.Use
	held := grants.Grant{
		ID:     use.Attempt.GrantID,
		Placed: grants.Candidate{Machine: "worker", Runner: "owner", Class: "pc"},
		Fleet:  &x.work.Reservation,
	}
	pool := &dispatchPool{fakeGatePools: &fakeGatePools{}, grant: held}
	work := x.dispatch.ports.Work
	host := newManagedPort().host
	dir := reportWorkspace(t, reportProject(reportGateName, testreport.FormatGoTestJSON, reportPath))
	run := gateRun{
		Live:     NewLiveRuns(nil),
		Argv:     x.work.Invocation.Launch,
		Dir:      dir,
		Base:     "base",
		Limit:    time.Minute,
		Host:     host,
		Gate:     reportGateName,
		StateDir: gateShortStateDir(t),
		Name:     "session",
		Ledger:   gateLedger{now: commandTestTime},
		Run:      store.ProcessRun{Step: "session", Round: 1},
		reviewed: sel,
	}
	return gateProbe{
		ingress: &FleetIngress{PoolCommands: pool, Resolve: work.Resolve, Binder: work, Transport: transport},
		host:    host,
		run:     run,
		req:     costLedgerRequest(grants.KindStepGate, x.work.Binding.Argv),
	}
}

func TestFleetR9_ReviewedCheckpoint(t *testing.T) {
	t.Run("checkpoint-before-start", func(t *testing.T) {
		x := newDispatchFixture(t)
		l := newReviewedLedger()
		sel := authorize(t, x, l, reviewedSelectorFor(x))
		l.instrument(x)
		x.work.Invocation.reviewed = sel
		l.reset()
		if _, err := x.dispatch.Run(t.Context(), x.work); err != nil {
			t.Fatalf("reviewed run: %v", err)
		}
		got := l.order()
		t.Logf("event order=%v checkpoints=%d starts=%d executions=%d", got, l.checkpoints, x.checks, x.starts)
		if !slices.Equal(got, []string{"checkpoint", "start", "execute"}) || l.checkpoints != 1 || x.checks != 1 ||
			x.starts != 1 || !exactUse(x.proposal.Use, x.work.Reservation.Use) {
			t.Fatalf("order=%v checkpoints=%d checks=%d starts=%d", got, l.checkpoints, x.checks, x.starts)
		}
		if p := l.placement; p.Generation != 1 || p.Grant != x.work.Reservation.Use.Attempt.GrantID ||
			p.Attempt != x.work.Reservation.Use.Attempt.AttemptID || p.Host != "worker" {
			t.Fatalf("checkpointed placement %+v", p)
		}
	})

	t.Run("stale-generation-refused-by-durable-record", func(t *testing.T) {
		x := newDispatchFixture(t)
		l := newReviewedLedger()
		durable := reviewedSelectorFor(x)
		l.durable = &durable
		claim := reviewedSelectorFor(x)
		claim.Identity.Generation = 2
		x.dispatch.ports.Reviewed = l.ports()
		if _, err := x.dispatch.ports.Reviewed.Open(t.Context(), claim); !errors.Is(err, ErrReviewedSubstitution) {
			t.Fatalf("generation 2 claim against durable generation 1: err=%v, want ErrReviewedSubstitution", err)
		}
	})

	t.Run("proof-generation-differs-from-queue-revision", func(t *testing.T) {
		x := newDispatchFixture(t)
		// The queue revision fences the request's queue. The proof generation is the occurrence's own identity, and the two differ.
		// The broker's admitted decision carries the same queue revision as the reservation it granted.
		x.state.Decisions[0].Batch.Actions[0].Target.Revision = 7
		x.work.Reservation.Use.Version.Revision = 7
		l := newReviewedLedger()
		sel := reviewedSelectorFor(x)
		sel.Identity.Generation = 3
		got := authorize(t, x, l, sel)
		l.instrument(x)
		x.work.Invocation.reviewed = got
		l.reset()
		if _, err := x.dispatch.Run(t.Context(), x.work); err != nil {
			t.Fatalf("generation 3 at queue revision 7 refused: %v", err)
		}
		if !slices.Equal(l.order(), []string{"checkpoint", "start", "execute"}) || x.starts != 1 ||
			l.placement.Generation != 3 {
			t.Fatalf("order=%v starts=%d placement=%+v", l.order(), x.starts, l.placement)
		}
	})

	t.Run("withheld-until-checkpoint-durable", func(t *testing.T) {
		x := newDispatchFixture(t)
		l := newReviewedLedger()
		sel := authorize(t, x, l, reviewedSelectorFor(x))
		l.instrument(x)
		l.hold = true
		x.work.Invocation.reviewed = sel
		done := make(chan error, 1)
		go func() { _, err := x.dispatch.Run(t.Context(), x.work); done <- err }()
		// Either the checkpoint is reached, or the run returns first. An early return is a refusal, so it fails here and is
		// never taken as success.
		select {
		case <-l.reached:
		case err := <-done:
			t.Fatalf(
				"run returned before its checkpoint was reached: err=%v checks=%d starts=%d",
				err,
				x.checks,
				x.starts,
			)
		}
		// The checkpoint is pending: no grant has been consumed and nothing has been staged or launched.
		if x.checks != 0 || x.starts != 0 {
			t.Fatalf("start withheld failed: checks=%d starts=%d", x.checks, x.starts)
		}
		t.Logf("withheld while checkpoint pending: checks=%d starts=%d", x.checks, x.starts)
		close(l.release)
		if err := <-done; err != nil || x.checks != 1 || x.starts != 1 {
			t.Fatalf("released run: err=%v checks=%d starts=%d", err, x.checks, x.starts)
		}
	})

	t.Run("checkpoint-refusal-withholds-start", func(t *testing.T) {
		x := newDispatchFixture(t)
		l := newReviewedLedger()
		sel := authorize(t, x, l, reviewedSelectorFor(x))
		l.instrument(x)
		l.refuse = errCheckpointRefused
		x.work.Invocation.reviewed = sel
		l.reset()
		_, err := x.dispatch.Run(t.Context(), x.work)
		t.Logf("refused checkpoint: order=%v err=%v", l.order(), err)
		if !errors.Is(err, errCheckpointRefused) || !slices.Equal(l.order(), []string{"checkpoint"}) ||
			x.checks != 0 || x.starts != 0 || x.proposal.Result != nil {
			t.Fatalf("refusal: err=%v order=%v checks=%d starts=%d", err, l.order(), x.checks, x.starts)
		}
	})

	t.Run("missing-authority-refused-before-any-callback", func(t *testing.T) {
		x := newDispatchFixture(t)
		l := newReviewedLedger()
		x.dispatch.ports.Reviewed = l.ports()
		l.instrument(x)
		plain := reviewedSelectorFor(x)
		x.work.Invocation.reviewed = &plain
		_, err := x.dispatch.Run(t.Context(), x.work)
		if !errors.Is(err, ErrReviewedAuthority) || len(l.order()) != 0 || x.checks != 0 || x.starts != 0 {
			t.Fatalf("unopened selector: err=%v order=%v checks=%d", err, l.order(), x.checks)
		}
	})

	t.Run("incomplete-ports-refused", func(t *testing.T) {
		x := newDispatchFixture(t)
		l := newReviewedLedger()
		sel := authorize(t, x, l, reviewedSelectorFor(x))
		l.instrument(x)
		x.dispatch.ports.Reviewed.Checkpoint = nil
		x.work.Invocation.reviewed = sel
		l.reset()
		_, err := x.dispatch.Run(t.Context(), x.work)
		if !errors.Is(err, ErrReviewedAuthority) || len(l.order()) != 0 || x.checks != 0 || x.starts != 0 {
			t.Fatalf("partial ports: err=%v order=%v checks=%d", err, l.order(), x.checks)
		}
	})

	t.Run("stale-selection-refused-without-launch", func(t *testing.T) {
		// The generation is not on the broker's use, so its substitution is refused by the durable record at reopen; see
		// stale-generation-refused-by-durable-record.
		for name, mutate := range map[string]func(*ReviewedSelector){
			"request": func(s *ReviewedSelector) { s.Identity.Request = "other" },
			"argv":    func(s *ReviewedSelector) { s.Launch.Argv = []string{"other"} },
		} {
			x := newDispatchFixture(t)
			l := newReviewedLedger()
			sel := reviewedSelectorFor(x)
			mutate(&sel)
			got := authorize(t, x, l, sel)
			l.instrument(x)
			x.work.Invocation.reviewed = got
			l.reset()
			_, err := x.dispatch.Run(t.Context(), x.work)
			if !errors.Is(err, ErrReviewedSubstitution) || len(l.order()) != 0 || x.checks != 0 || x.starts != 0 {
				t.Fatalf("%s: err=%v order=%v checks=%d", name, err, l.order(), x.checks)
			}
		}
	})

	t.Run("ordinary-control-unchanged", func(t *testing.T) {
		x := newDispatchFixture(t)
		l := newReviewedLedger()
		authorize(t, x, l, reviewedSelectorFor(x))
		// Ordinary work carries no reviewed selector on either side: its fresh provenance and invocation are both nil.
		castTo[*dispatchWork](t, x.dispatch.ports.Work).source.reviewed = nil
		l.instrument(x)
		l.reset()
		if _, err := x.dispatch.Run(t.Context(), x.work); err != nil {
			t.Fatalf("ordinary run: %v", err)
		}
		if got := l.order(); !slices.Equal(got, []string{"start", "execute"}) || l.checkpoints != 0 || x.starts != 1 {
			t.Fatalf("ordinary control: order=%v checkpoints=%d starts=%d", got, l.checkpoints, x.starts)
		}
	})

	t.Run("gate-refusal-missing-or-incomplete-authority", func(t *testing.T) {
		for name, prepare := range map[string]func(*testing.T, *dispatchFixture, *reviewedLedger) *ReviewedSelector{
			"missing": func(_ *testing.T, x *dispatchFixture, l *reviewedLedger) *ReviewedSelector {
				x.dispatch.ports.Reviewed = l.ports()
				sel := reviewedSelectorFor(x)
				return &sel
			},
			"incomplete": func(t *testing.T, x *dispatchFixture, l *reviewedLedger) *ReviewedSelector {
				t.Helper()
				sel := authorize(t, x, l, reviewedSelectorFor(x))
				x.dispatch.ports.Reviewed.Checkpoint = nil
				return sel
			},
		} {
			x := newDispatchFixture(t)
			l := newReviewedLedger()
			sel := prepare(t, x, l)
			l.instrument(x)
			transport := &countingTransport{FleetTransport: x.dispatch}
			probe := newGateProbe(t, x, transport, sel)
			_, err := runGrantedGate(t.Context(), probe.ingress, probe.req, probe.run)
			t.Logf(
				"%s: refused err=%v transport-runs=%d order=%v launches=%d",
				name,
				err,
				transport.runs,
				l.order(),
				probe.host.calls.Load(),
			)
			if !errors.Is(err, ErrReviewedAuthority) || probe.host.calls.Load() != 0 || x.checks != 0 ||
				x.starts != 0 || x.proposal.Result != nil || len(l.order()) != 0 {
				t.Fatalf("%s: err=%v launches=%d checks=%d starts=%d order=%v", name, err,
					probe.host.calls.Load(), x.checks, x.starts, l.order())
			}
		}
	})

	t.Run("non-managed-course-refused-without-launch", func(t *testing.T) {
		// A pool the ruled broker does not own runs the gate locally. Reviewed work is refused there before any launch.
		x := newDispatchFixture(t)
		l := newReviewedLedger()
		sel := authorize(t, x, l, reviewedSelectorFor(x))
		l.instrument(x)
		probe := newGateProbe(t, x, nil, sel)
		_, err := runGrantedGate(t.Context(), &fakeGatePools{}, probe.req, probe.run)
		t.Logf("local course: err=%v launches=%d order=%v", err, probe.host.calls.Load(), l.order())
		if !errors.Is(err, ErrReviewedAuthority) || probe.host.calls.Load() != 0 || x.checks != 0 || x.starts != 0 ||
			len(l.order()) != 0 {
			t.Fatalf(
				"local course: err=%v launches=%d checks=%d order=%v",
				err,
				probe.host.calls.Load(),
				x.checks,
				l.order(),
			)
		}
		// A ruled course with no managed transport cannot place the work either, and nothing launches.
		ruled := newGateProbe(t, x, nil, sel)
		if _, err = runGrantedGate(t.Context(), ruled.ingress, ruled.req, ruled.run); err == nil ||
			ruled.host.calls.Load() != 0 || x.checks != 0 || x.starts != 0 || len(l.order()) != 0 {
			t.Fatalf(
				"ruled course without transport: err=%v launches=%d order=%v",
				err,
				ruled.host.calls.Load(),
				l.order(),
			)
		}
	})

	t.Run("gate-managed-control-checkpoints-once", func(t *testing.T) {
		x := newDispatchFixture(t)
		l := newReviewedLedger()
		sel := authorize(t, x, l, reviewedSelectorFor(x))
		use := x.work.Reservation.Use
		x.observe = func(ctx context.Context, o ft.Observer) error {
			if err := x.ReplayResult(ctx, transportKey(use.Attempt), o); err != nil {
				return err
			}
			return o.Pulse(ctx, x.committed.Fence, x.committed.Receipt.Readings)
		}
		l.instrument(x)
		transport := &countingTransport{FleetTransport: x.dispatch}
		probe := newGateProbe(t, x, transport, sel)
		result, err := runGrantedGate(t.Context(), probe.ingress, probe.req, probe.run)
		t.Logf(
			"managed control: exit=%d order=%v checkpoints=%d starts=%d",
			result.Exit,
			l.order(),
			l.checkpoints,
			x.starts,
		)
		if err != nil || result.Exit != 75 || transport.runs != 1 || l.checkpoints != 1 || x.starts != 1 ||
			!slices.Equal(l.order(), []string{"checkpoint", "start", "execute"}) {
			t.Fatalf("control: result=%+v err=%v order=%v", result, err, l.order())
		}
	})
}

// TestFleetR9_ReviewedBindRefusesWithoutAuthority checks the production binding of a reviewed return: ordinary work has no
// binding, and a reviewed return on a transport without the coordinator's ports, or without the binder, is refused before any
// evidence is accepted.
func TestFleetR9_ReviewedBindRefusesWithoutAuthority(t *testing.T) {
	sel := reviewedSelector()
	imported := ReviewedImported{Digest: "digest"}
	if (&gateCourse{}).reviewedBind() != nil {
		t.Fatal("ordinary work supplied a reviewed binding")
	}
	zero := &fleetDispatch{}
	if err := zero.bindReviewed(t.Context(), sel, imported); !errors.Is(err, ErrReviewedAuthority) {
		t.Fatalf("dispatch without reviewed ports bound a return: %v", err)
	}
	course := &gateCourse{run: gateRun{reviewed: &sel}, ingress: &FleetIngress{}}
	if err := course.reviewedBind()(t.Context(), imported); !errors.Is(err, ErrReviewedAuthority) {
		t.Fatalf("transport without a reviewed binder accepted evidence: %v", err)
	}
}

package delivery

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
	"github.com/joshsymonds/orrery/internal/delivery/scheduling/transport"
	"github.com/joshsymonds/orrery/internal/fleettest"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/waittest"
)

func TestSamplingKeepsExistingDeadline(t *testing.T) {
	c := New(nil, nil, t.TempDir(), "local", nil, nil)
	now := time.Now()
	c.now = func() time.Time { return now }
	h := schedulerBuilder()
	for _, quiet := range []bool{false, true} {
		every := observeEvery
		if quiet {
			every = observeQuiet
		}
		snap := fleet.Snapshot{
			At:    now,
			Hosts: []fleet.HostStatus{{Host: h, SeenAt: now.Add(time.Second - every + retryAfter)}},
			Live:  []fleet.Reservation{{Host: h.ID, Request: fleet.Request{Quiet: quiet}}},
		}
		if delay := c.observeHosts(t.Context(), snap); delay > retryAfter+time.Second || delay <= 0 {
			t.Errorf("quiet=%t: next sample in %v, due within %v", quiet, delay, retryAfter+time.Second)
		}
	}
}

func TestQueuedWorkKeepsHostExpiryWake(t *testing.T) {
	ctx := t.Context()
	c := New(nil, nil, t.TempDir(), "local", nil, nil)
	now := time.Now()
	c.now = func() time.Time { return now }
	c.ledger = fleet.New(new(fleet.Memory), fleet.DefaultPolicy(), c.now)
	h := schedulerBuilder()
	h.Transient = true
	h.ExpiresAt = now.Add(time.Second)
	if err := c.ledger.SetHost(ctx, h); err != nil {
		t.Fatal(err)
	}
	q := fleet.Request{
		ID:       "waiting",
		Project:  "other",
		Design:   "test",
		Platform: h.Platform,
		Need:     h.Capacity,
		Limit:    time.Minute,
	}
	if err := c.ledger.Enqueue(ctx, q); err != nil {
		t.Fatal(err)
	}
	delay, err := c.placeRound(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if delay != time.Second {
		t.Errorf("membership expires in one second, wake in %v", delay)
	}
}

func TestOnlyAdmissibleProbesDelayPlanning(t *testing.T) {
	c := New(nil, nil, t.TempDir(), "local", nil, nil)
	now := time.Now()
	c.now = func() time.Time { return now }
	h := schedulerBuilder()
	h.Projects = []string{"project"}
	h.Capacity.Storage = 64 * mebibyte
	ready := h
	ready.ID = "ready"
	ready.Capacity.Storage = 512 * mebibyte
	q := fleet.Request{Project: "project", Platform: h.Platform, SetupStorage: 80 * mebibyte}
	snap := fleet.Snapshot{
		At: now,
		Hosts: []fleet.HostStatus{
			{Host: h, Owner: fleet.OwnerPolicy{ReservedUntil: now.Add(time.Second)}},
			{Host: ready, Fresh: true, Free: ready.Capacity},
		},
		Queue: []fleet.Queued{{Request: q}},
	}
	c.placing.probing[h.ID] = now
	check := func(want time.Duration) {
		t.Helper()
		if got := c.awaitAnswers(snap); got != want {
			t.Errorf("probe hold = %v, want %v", got, want)
		}
	}
	check(0)
	now = now.Add(time.Second)
	snap.At = now
	c.placing.probing[h.ID] = now
	check(0)
	if !snap.Relevant(snap.Hosts[1]) {
		t.Fatal("ready host excluded")
	}
	snap.Queue[0].Request.SetupStorage = 64 * mebibyte
	check(answerWithin)
	pinned := q
	pinned.Hosts = []string{ready.ID}
	snap.Queue = append(snap.Queue, fleet.Queued{Request: pinned})
	check(0)
	snap.Queue = snap.Queue[:1]
	snap.PlacementOff = true
	check(0)
}

func TestOnlyRunnablePinSkipsProbeComparison(t *testing.T) {
	c := New(nil, nil, t.TempDir(), "local", nil, nil)
	now := time.Now()
	c.now = func() time.Time { return now }
	h := schedulerBuilder()
	slow := h
	slow.ID = "slow"
	c.placing.probing[slow.ID] = now.Add(-time.Second)
	flexible := fleet.Request{ID: "flexible", Platform: h.Platform, Need: fleet.Resources{MilliCPU: 1000}}
	pin := flexible
	pin.ID, pin.Hosts = "pin", []string{h.ID}
	snap := fleet.Snapshot{
		At: now,
		Hosts: []fleet.HostStatus{
			{Host: h, Fresh: true, Free: h.Capacity},
			{Host: slow},
		},
		Queue: []fleet.Queued{{Request: flexible}, {Request: pin}},
	}
	check := func(reason string, want time.Duration) {
		t.Helper()
		if got := c.awaitAnswers(snap); got != want {
			t.Errorf("%s: waited %v, want %v", reason, got, want)
		}
	}
	const compare = answerWithin - time.Second
	ready := &snap.Hosts[0]
	ready.Unmanaged.MilliCPU = 3001
	ready.Free.MilliCPU = 999
	check("unmanaged load", compare)
	ready.Unmanaged.MilliCPU--
	ready.Free.MilliCPU++
	check("exact fit", 0)
	ready.Unmanaged = fleet.Resources{}
	ready.Free = h.Capacity
	snap.Live = []fleet.Reservation{{Host: h.ID, Request: fleet.Request{ID: "live"}, Held: flexible.Need}}
	ready.Held = flexible.Need
	ready.Free.MilliCPU -= ready.Held.MilliCPU
	ready.Host.Slots = 1
	check("last slot reserved", compare)
	ready.Host.Slots = 2
	snap.Live[0].Request.Quiet = true
	check("quiet reservation", compare)
	snap.Live[0].Request.Quiet = false
	check("room beside reservation", 0)
	snap.Queue[1].Declined = pin.Hosts
	snap.Queue[1].DeclinedUntil = now.Add(time.Minute)
	check("declined host", compare)
}

func (f *captureFixture) measuredPinOrder(t *testing.T, h fleet.Host, id string) *order {
	t.Helper()
	ctx := t.Context()
	s := f.state(t)
	a := &v1.CommandAttempt{
		Id: id, Submitted: f.now().UnixMilli(),
		Manifest: &v1.InputManifest{Environment: s.Environment.Version, Revision: f.base},
		Schedule: &v1.Schedule{Cpus: 1, MemoryMib: 4096, StorageMib: 4096, Seconds: 60, Platform: h.Platform},
	}
	err := f.newOrder(s, a, h.ID, []string{"true"}, func(pack string) (transport.Source, error) {
		return transport.Commit(ctx, f.repo, f.base, "", pack)
	})
	if err != nil {
		t.Fatal(err)
	}
	o, err := readRecord[order](f.spool(a), orderFile)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.prepareOrder(ctx, f.spool(a), o); err != nil {
		t.Fatal(err)
	}
	return o
}

func TestMeasuredPinKeepsProbeComparison(t *testing.T) {
	ctx := t.Context()
	f := newCaptureFixture(t)
	now := time.Now()
	c := f.Controller
	c.now = func() time.Time { return now }
	c.ledger = fleet.New(ledgerStorage{f.db}, fleet.DefaultPolicy(), c.now)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	const gib = 1 << 30
	s := f.state(t)
	f.discover(ctx, s)
	must(f.save(ctx, s))
	h := schedulerBuilder()
	h.Capacity.Memory = 8 * gib
	h.Capacity.Storage = 8 * gib
	must(c.ledger.SetHost(ctx, h))
	observe := func(host string, memory, storage int64) {
		t.Helper()
		_, err := c.ledger.Observe(ctx, fleet.Observation{
			Host: host, Boot: "boot", At: now,
			Unmanaged: fleet.Resources{Memory: h.Capacity.Memory - memory, Storage: h.Capacity.Storage - storage},
		})
		must(err)
	}
	observe(h.ID, h.Capacity.Memory, h.Capacity.Storage)
	// Reconstruct the pre-upgrade digest independently of today's writeOrder.
	old := f.measuredPinOrder(t, h, "past")
	old.Request.Project = sourceKey(s.Environment)
	n := old.Schedule
	old.Request.Workload = digestOf([]any{
		old.Request.Project, old.Argv, old.Source.Tree, old.Source.Comparison, old.Environment, h.Platform,
		n.Cpus, n.MemoryMib, n.StorageMib, n.Devices, n.Quiet, n.External, n.Capabilities, n.Isolation, n.Seconds,
	})
	must(c.ledger.Enqueue(ctx, old.Request))
	scheduleOne := func() fleet.Reservation {
		t.Helper()
		r, err := c.ledger.Schedule(ctx)
		must(err)
		if len(r.Admitted) != 1 {
			t.Fatal(r)
		}
		return r.Admitted[0]
	}
	past := scheduleOne()
	_, err := c.ledger.Launch(ctx, past.Ticket, past.Boot)
	must(err)
	_, err = c.ledger.Finish(ctx, fleet.Receipt{
		Ticket: past.Ticket, Boot: past.Boot, At: now, Outcome: fleet.OutcomeSucceeded,
		Peak: fleet.Resources{Memory: 6 * gib, Storage: 6 * gib},
	})
	must(err)
	_, err = c.ledger.Release(ctx, past.Ticket)
	must(err)

	upgraded := &scheduledStorage{ledgerStorage: ledgerStorage{f.db}, controller: c}
	c.ledger = fleet.New(upgraded, fleet.DefaultPolicy(), c.now)
	slow := h
	slow.ID = "slow"
	must(c.ledger.SetHost(ctx, slow))
	must(c.ledger.ApplyPolicy(ctx, fleet.PolicyChange{
		Host: slow.ID, Revision: schedulerSnapshot(t, c).Hosts[1].Owner.Revision,
		Action: "prefer", Project: "other", Message: "prefer-other",
	}))
	c.placing.probing[slow.ID] = now.Add(-time.Second)
	pin := f.measuredPinOrder(t, h, "pin").Request
	if pin.Project != projectOf(s.Environment) || pin.Project == old.Request.Project {
		t.Errorf("fresh pin did not use the Git project, got %q", pin.Project)
	}
	if pin.Workload != old.Request.Workload {
		t.Errorf("fresh workload %q, want legacy workload %q", pin.Workload, old.Request.Workload)
	}
	must(c.queueRun(ctx, pin))
	must(c.ledger.Enqueue(ctx, fleet.Request{
		ID: "flexible", Project: "other", Design: "other", Platform: h.Platform, Need: pin.Need, Limit: pin.Limit,
	}))
	observe(h.ID, 6*gib, 6*gib)
	if got := c.awaitAnswers(schedulerSnapshot(t, c)); got != 0 {
		t.Errorf("pin fits its measured peak, waited %v", got)
	}
	observe(h.ID, 6*gib, 5*gib)
	if got := c.awaitAnswers(schedulerSnapshot(t, c)); got != answerWithin-time.Second {
		t.Errorf("pin needs 6 GiB storage with only 5 GiB free, waited %v for preferred host", got)
	}
	observe(h.ID, 5*gib, 6*gib)
	if got := c.awaitAnswers(schedulerSnapshot(t, c)); got != answerWithin-time.Second {
		t.Errorf("pin needs 6 GiB with only 5 GiB free, waited %v for preferred host", got)
	}
	observe(slow.ID, 5*gib, 5*gib)
	if r := scheduleOne(); r.Request.ID != "flexible" || r.Host != slow.ID {
		t.Fatal("expected only flexible work on its preferred host", r)
	}
	observe(h.ID, 6*gib, 6*gib)
	if r := scheduleOne(); r.Request.ID != pin.ID || r.Held.Memory != 6*gib || r.Held.Storage != 6*gib {
		t.Fatal("expected the fresh pin to reserve both measured peaks", r)
	}
}

func TestPinnedProbesIgnoreUnrelatedBudgets(t *testing.T) {
	c := New(nil, nil, t.TempDir(), "local", nil, nil)
	now := time.Now()
	c.now = func() time.Time { return now }
	slow := schedulerBuilder()
	c.placing.probing[slow.ID] = now
	wait := fleet.Request{ID: "wait", Hosts: []string{slow.ID}, Platform: slow.Platform, Need: slow.Capacity}
	snap := fleet.Snapshot{
		At:      now,
		Hosts:   []fleet.HostStatus{{Host: slow, SeenAt: now}},
		Queue:   []fleet.Queued{{Request: wait}},
		Budgets: []fleet.BudgetStatus{{ID: "active", LimitMicros: 60, CommittedMicros: 1}},
	}
	addPins := func(n int) {
		for range n {
			h := schedulerBuilder()
			h.ID = fmt.Sprintf("worker-%d", len(snap.Hosts))
			h.MicrosPerHour = 3600
			snap.Hosts = append(snap.Hosts, fleet.HostStatus{Host: h, Fresh: true, SeenAt: now, Free: h.Capacity})
			q := fleet.Request{
				ID:       h.ID,
				Hosts:    []string{h.ID},
				Platform: h.Platform,
				Need:     h.Capacity,
				Limit:    time.Minute,
				Budget:   "active",
			}
			snap.Queue = append(snap.Queue, fleet.Queued{Request: q})
		}
	}
	allocs := func() float64 {
		return testing.AllocsPerRun(2, func() {
			c.observeHosts(t.Context(), snap)
			if got := c.awaitAnswers(snap); got != answerWithin {
				t.Fatalf("unfunded pin bypassed comparison: %v", got)
			}
		})
	}
	addPins(8)
	small := allocs()
	addPins(24)
	before := allocs()
	if before > 6*small {
		t.Errorf("quadrupling pins and hosts increased allocations from %.0f to %.0f", small, before)
	}
	for i := range 256 {
		snap.Budgets = append(snap.Budgets, fleet.BudgetStatus{ID: fmt.Sprintf("past-%03d", i)})
	}
	if after := allocs(); after > before+100 {
		t.Errorf("unrelated budgets increased allocations per probe round from %.0f to %.0f", before, after)
	}
}

func TestOwnerExpiryDuringRetention(t *testing.T) {
	start := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
	driver, err := clock.NewDriver(t.TempDir(), start)
	if err != nil {
		t.Fatal(err)
	}
	driven, err := clock.OpenDriven(driver.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer driven.Close()
	c := New(nil, nil, t.TempDir(), "local", slog.Default(), driven)
	c.ledger = fleet.New(new(fleet.Memory), fleet.DefaultPolicy(), c.now)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	h := schedulerBuilder()
	if err = c.ledger.SetHost(ctx, h); err != nil {
		t.Fatal(err)
	}
	s := schedulerSnapshot(t, c)
	if err = c.ledger.ApplyPolicy(
		ctx,
		fleet.PolicyChange{
			Host:     h.ID,
			Action:   "reserve",
			Revision: s.Hosts[0].Owner.Revision,
			Message:  "book",
			Until:    start.Add(10 * time.Second),
		},
	); err != nil {
		t.Fatal(err)
	}
	// Hold the first output sweep at the point where it reads the retention date.
	dir := filepath.Join(c.root, "commands", "finished")
	if err = os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err = mark(dir, packFile); err != nil {
		t.Fatal(err)
	}
	pipe := filepath.Join(dir, outputsSeen)
	if err = syscall.Mkfifo(pipe, 0600); err != nil {
		t.Fatal(err)
	}
	c.startFleet(ctx)
	defer func() { cancel(); c.Wait() }()
	writer, err := os.OpenFile(pipe, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if err = driver.AwaitWaitOf(ctx, 10*time.Second); err != nil {
		t.Fatal("expiry timer blocked by retention", err)
	}
	if err = driver.Advance(10 * time.Second); err != nil {
		t.Fatal(err)
	}
	waittest.Until(
		t,
		nil,
		"reconcile during sweep",
		func() bool { return schedulerSnapshot(t, c).PolicyDeadline.IsZero() },
	)
}

func TestSlowSuccessfulProbeDoesNotImmediatelyRepeat(t *testing.T) {
	f := newCaptureFixture(t)
	var calls atomic.Int32
	node := func(ctx context.Context, root, scope string, q *wire.CommandWork) (*wire.CommandAnswer, error) {
		if q.Operation == sampleCommand && q.Directory != identityOnly {
			calls.Add(1)
		}
		return idleNode(ctx, root, scope, q)
	}
	f.scheduledHost(t, fleettest.Options{RunCommand: node}, &v1.FleetHost{Name: "builder", Cpus: 4, MemoryMib: 8192})
	calls.Store(0)
	start := time.Now()
	f.now = func() time.Time {
		if calls.Load() > 0 {
			return start.Add(4 * time.Second)
		}
		return start
	}
	f.observeLater(t.Context(), "builder")
	f.Wait()
	snap := schedulerSnapshot(t, f.Controller)
	if calls.Load() != 1 || !snap.Hosts[0].SeenAt.Equal(start) {
		t.Fatal("probe must retain its start time", calls.Load(), snap.Hosts)
	}
	snap.Live = []fleet.Reservation{{Host: "builder", Request: fleet.Request{Quiet: true}}}
	delay := f.observeHosts(t.Context(), snap)
	f.Wait()
	if calls.Load() != 1 || delay <= 0 || delay > observeQuiet {
		t.Fatalf("probe completion started another scan: calls %d, delay %v", calls.Load(), delay)
	}
}

func TestSchedulerExplainsUnansweredDispatch(t *testing.T) {
	ctx := t.Context()
	c := New(nil, nil, t.TempDir(), "local", nil, nil)
	now := time.Now()
	policy := fleet.DefaultPolicy()
	policy.DecideWithin = 0
	c.ledger = fleet.New(new(fleet.Memory), policy, func() time.Time { return now })
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	h := schedulerBuilder()
	h.Projects = []string{"project"}
	h.MicrosPerHour = 3600
	for _, id := range []string{"a", "b"} {
		h.ID = id
		must(c.ledger.SetHost(ctx, h))
		_, err := c.ledger.Observe(ctx, fleet.Observation{Host: id, Boot: "boot", At: now})
		must(err)
	}
	must(c.ledger.SetBudget(ctx, "design", 60))
	q := fleet.Request{
		ID:       "lost",
		Project:  "project",
		Design:   "design",
		Budget:   "design",
		Hosts:    []string{"a"},
		Platform: h.Platform,
		Need:     h.Capacity,
		Limit:    time.Minute,
	}
	must(c.ledger.Enqueue(ctx, q))
	schedule := func() fleet.Round { r, err := c.ledger.Schedule(ctx); must(err); return r }
	first := schedule()
	if len(first.Admitted) != 1 {
		t.Fatal(first)
	}
	ticket := first.Admitted[0].Ticket
	_, err := c.ledger.Launch(ctx, ticket, "boot")
	must(err)
	_, err = c.ledger.Interrupt(ctx, "a", "boot")
	must(err)
	q.ID, q.Hosts = "next", []string{"b"}
	must(c.ledger.Enqueue(ctx, q))
	round := schedule()
	snap := schedulerSnapshot(t, c)
	c.publishRound(round, snap)
	facts := c.schedulingFacts(snap)
	if !strings.Contains(facts, "0 active") || !strings.Contains(facts, "60 held for unanswered dispatches") ||
		strings.Contains(facts, "running work") {
		t.Fatal(facts)
	}
	must(c.ledger.ConfirmUnstarted(ctx, ticket))
	if r := schedule(); len(r.Admitted) != 1 || r.Admitted[0].Host != "b" {
		t.Fatal(r)
	}
}

func TestResumeWithoutUnrecordedStorageWalk(t *testing.T) {
	f := newCaptureFixture(t)
	var walks, identities atomic.Int32
	node := func(ctx context.Context, root, scope string, q *wire.CommandWork) (*wire.CommandAnswer, error) {
		if q.Operation == sampleCommand {
			if q.Directory == identityOnly {
				identities.Add(1)
			} else {
				walks.Add(1)
			}
		}
		return idleNode(ctx, root, scope, q)
	}
	f.scheduledHost(t, fleettest.Options{RunCommand: node}, &v1.FleetHost{Name: "builder", Cpus: 4, MemoryMib: 8192})
	walks.Store(0)
	identities.Store(0)
	for _, req := range []*v1.FleetRequest{
		{OperationId: "drain", Action: &v1.FleetRequest_Drain{Drain: "builder"}},
		{OperationId: "resume", Action: &v1.FleetRequest_Resume{Resume: "builder"}},
	} {
		if err := f.changeFleet(t.Context(), req); err != nil {
			t.Fatal(err)
		}
	}
	if walks.Load() != 0 || identities.Load() != 1 {
		t.Fatalf(
			"drain/resume made %d unrecorded storage walks and %d identity probes",
			walks.Load(),
			identities.Load(),
		)
	}
}

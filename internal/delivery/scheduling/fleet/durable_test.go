package fleet_test

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/store/pgtest"
)

// database is the adapter a controller supplies, here over the store's versioned records.
type database struct{ *store.Store }

func (d database) Load(ctx context.Context) (int64, []byte, error) {
	record, _, err := d.Delivery(ctx, "fleet")
	return record.Version, record.Data, err
}

func (d database) Save(ctx context.Context, version int64, data []byte) error {
	err := d.SaveDeliveryVersion(ctx, store.DeliveryRecord{ID: "fleet", Version: version, Data: data}, nil, nil)
	if errors.Is(err, store.ErrDeliveryConflict) {
		return errors.Join(fleet.ErrConflict, err)
	}
	return err
}

func open(t *testing.T, path string) *store.Store {
	t.Helper()
	pgtest.Seed(t, path)
	s, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestLedgerSurvivesControllerRestarts(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	y := newYard(t)
	// Every step runs in a new controller, as if the previous one died straight after committing.
	restart := func() {
		s := open(t, path)
		t.Cleanup(func() { _ = s.Close() })
		y.storage = database{s}
		y.Ledger = fleet.New(y.storage, y.policy, y.clock.now)
	}
	restart()
	y.join(hostA(), hostB())
	y.enqueue(job("test", size(4, 8, 0)), job("gpu", size(6, 12, 1)))
	restart()
	y.round()
	restart()
	pending := y.snapshot().Live
	if len(pending) != 2 || pending[0].Phase != fleet.Reserved {
		t.Fatalf("a new controller found %+v, want two reservations to dispatch", pending)
	}
	y.launch(pending[0])
	restart()
	if g, err := y.Launch(t.Context(), pending[0].Ticket, pending[0].Boot); err != nil || g.First {
		t.Errorf("recovered launch = %+v, %v; want the earlier grant", g, err)
	}
	y.pass(time.Minute)
	y.finish(pending[0], time.Minute)
	restart()
	y.replayFinish(pending[0])
	if s := y.snapshot(); s.Totals.Launches != 1 || s.Totals.Succeeded != 1 || len(s.Live) != 1 {
		t.Errorf("after the restarts: %+v", s.Totals)
	}
}

// replayFinish replays a receipt and release whose replies were lost.
func (y *yard) replayFinish(r fleet.Reservation) {
	y.t.Helper()
	settled := y.snapshot().Settled
	if len(settled) != 1 || settled[0].Receipt == nil {
		y.t.Fatalf("settled = %+v", settled)
	}
	_, err := y.Finish(y.t.Context(), *settled[0].Receipt)
	y.must(err)
	_, err = y.Release(y.t.Context(), r.Ticket)
	y.must(err)
}

func TestConcurrentControllersShareOneDatabase(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	y := newYard(t)
	const controllers = 4
	ledgers := make([]*fleet.Ledger, controllers)
	for i := range ledgers {
		s := open(t, path)
		t.Cleanup(func() { _ = s.Close() })
		ledgers[i] = fleet.New(database{s}, y.policy, y.clock.now)
	}
	y.Ledger = ledgers[0]
	y.join(hostA(), hostB())
	var wg sync.WaitGroup
	errs := make([]error, controllers)
	for i, ledger := range ledgers {
		wg.Go(func() {
			for n := range 3 {
				err := ledger.Enqueue(t.Context(), job(fmt.Sprintf("job-%d-%d", i, n), size(4, 4, 0),
					func(r *fleet.Request) { r.Design = fmt.Sprintf("design-%d", i) }))
				_, scheduleErr := ledger.Schedule(t.Context())
				errs[i] = errors.Join(errs[i], err, scheduleErr)
			}
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
	s := y.snapshot()
	fences := map[int64]bool{}
	used := map[string]int64{}
	for _, r := range s.Live {
		fences[r.Ticket.Fence] = true
		used[r.Host] += r.Held.MilliCPU
	}
	if len(s.Live) != 3 || len(fences) != 3 || used["a"] != 8000 || used["b"] != 4000 || len(s.Queue) != 9 {
		t.Errorf("live %d with %d fences, use %v, queue %d; want three starts and nine waiting",
			len(s.Live), len(fences), used, len(s.Queue))
	}
}

// lostReply commits the next save and then reports a failure.
type lostReply struct {
	fleet.Storage
	armed bool
}

var errLost = errors.New("connection lost")

func (l *lostReply) Save(ctx context.Context, version int64, data []byte) error {
	if err := l.Storage.Save(ctx, version, data); err != nil {
		return err
	}
	if l.armed {
		l.armed = false
		return errLost
	}
	return nil
}

func TestLostRepliesCannotRepeatAnEffect(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	lossy := &lostReply{Storage: y.storage}
	y.Ledger = fleet.New(lossy, y.policy, y.clock.now)
	y.join(hostA())
	y.enqueue(job("once", size(1, 1, 0)))
	lossy.armed = true
	_, err := y.Schedule(t.Context())
	wantErr(t, "a schedule whose reply was lost", err, errLost)
	if r := y.round(); len(r.Admitted) != 0 {
		t.Errorf("a second round admitted %+v", r.Admitted)
	}
	a := y.snapshot().Live[0]
	lossy.armed = true
	_, err = y.Launch(t.Context(), a.Ticket, a.Boot)
	wantErr(t, "a launch whose reply was lost", err, errLost)
	if g, launchErr := y.Launch(t.Context(), a.Ticket, a.Boot); launchErr != nil || g.First {
		t.Errorf("repeated launch = %+v, %v", g, launchErr)
	}
}

// A controller can stop between any two operations, and an elastic member can come and go meanwhile. No history of
// events may overbook a host or account for a launch twice.
func TestInterleavedEventsKeepEveryLimit(t *testing.T) {
	t.Parallel()
	for seed := range uint64(12) {
		rng := rand.New(rand.NewPCG(seed, 1))
		y := newYard(t, func(p *fleet.Policy) { p.DecideWithin = time.Duration(seed%2) * 30 * time.Second })
		y.join(hostA(), hostB())
		launches, boots := map[fleet.Ticket]bool{}, 1
		for i := range 150 {
			y.Ledger = fleet.New(y.storage, y.policy, y.clock.now)
			s := y.snapshot()
			switch pick := rng.IntN(10); {
			case pick < 4:
				y.enqueue(
					job(fmt.Sprintf("job-%d", i), size(int64(1+rng.IntN(6)), int64(1+rng.IntN(12)), int64(rng.IntN(2))),
						func(r *fleet.Request) { r.Quiet, r.Priority = rng.IntN(6) == 0, rng.IntN(3) }),
				)
			case pick < 8 && len(s.Live) > 0:
				r := s.Live[rng.IntN(len(s.Live))]
				switch r.Phase {
				case fleet.Reserved:
					g, err := y.Launch(t.Context(), r.Ticket, r.Boot)
					var refused *fleet.IneligibleError
					if err != nil && !errors.As(err, &refused) {
						t.Fatal(err)
					}
					if g.First {
						_, ackErr := y.Started(t.Context(), r.Ticket)
						y.must(ackErr)
					}
					launches[r.Ticket] = launches[r.Ticket] || g.First
				default:
					y.finish(r, time.Minute)
				}
			case pick == 8:
				boots++
				y.report(fleet.Observation{Host: "b", Boot: fmt.Sprintf("b-boot-%d", boots)})
			default:
				y.pass(time.Duration(rng.IntN(180)) * time.Second)
			}
			y.round()
			y.audit(seed)
		}
		started := 0
		for _, first := range launches {
			if first {
				started++
			}
		}
		if got := y.snapshot().Totals; got.Launches != started {
			t.Errorf("seed %d: accounted for %d launches, %d happened", seed, got.Launches, started)
		}
	}
}

// audit adds up live reservations without the ledger's own arithmetic.
func (y *yard) audit(seed uint64) {
	y.t.Helper()
	s := y.snapshot()
	for _, h := range s.Hosts {
		var cpu, memory, gpus int64
		count, quietCount := 0, 0
		for _, r := range s.Live {
			if r.Host != h.Host.ID {
				continue
			}
			count++
			cpu, memory, gpus = cpu+r.Held.MilliCPU, memory+r.Held.Memory, gpus+r.Held.Devices["gpu"]
			if r.Request.Quiet {
				quietCount++
			}
			if r.Boot != h.Boot {
				y.t.Fatalf("seed %d: %v is held for a boot that is gone", seed, r.Ticket)
			}
		}
		full := h.Host.Capacity
		if cpu > full.MilliCPU || memory > full.Memory || gpus > full.Devices["gpu"] || quietCount > 0 && count > 1 {
			y.t.Fatalf("seed %d: %s is overbooked: %+v", seed, h.Host.ID, s.Live)
		}
	}
	t := s.Totals
	if ended := t.Succeeded + t.Interrupted; ended != len(s.Settled) {
		y.t.Fatalf("seed %d: %d outcomes for %d settled executions", seed, ended, len(s.Settled))
	}
}

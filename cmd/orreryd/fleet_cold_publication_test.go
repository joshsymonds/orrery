package main

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleetinstall"
)

// coldSourceFake supplies the journal head and the remote probe from memory.
// The probe may block; the fake records how often each seam ran.
type coldSourceFake struct {
	mu     sync.Mutex
	head   fleetinstall.PremeasureIdentity
	heads  int
	probes int
	probe  func(context.Context, fleetinstall.PremeasureIdentity) error
}

func (f *coldSourceFake) source() coldSource {
	return coldSource{
		Head: func(context.Context) (fleetinstall.PremeasureIdentity, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.heads++
			return f.head, nil
		},
		Probe: func(ctx context.Context, id fleetinstall.PremeasureIdentity) error {
			f.mu.Lock()
			f.probes++
			probe := f.probe
			f.mu.Unlock()
			if probe != nil {
				return probe(ctx, id)
			}
			return nil
		},
	}
}

func (f *coldSourceFake) setHead(id fleetinstall.PremeasureIdentity) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.head = id
}

func (f *coldSourceFake) calls() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.heads, f.probes
}

func TestFleetR9_ColdPublication(t *testing.T) {
	a := coldWant()
	b := a
	b.Generation, b.LaunchOperation, b.JournalRevision = 4, "launch-4", 8

	t.Run("passive-construction", func(t *testing.T) {
		src := &coldSourceFake{head: a}
		if _, err := newColdPublication(src.source()); err != nil {
			t.Fatalf("construct cold publication: %v", err)
		}
		if heads, probes := src.calls(); heads+probes != 0 {
			t.Fatalf("construction read journal or probed: heads=%d probes=%d", heads, probes)
		}
	})

	t.Run("refuses-incomplete-source", func(t *testing.T) {
		src := &coldSourceFake{head: a}
		s := src.source()
		s.Probe = nil
		if _, err := newColdPublication(s); !errors.Is(err, errColdPort) {
			t.Fatalf("missing probe: %v", err)
		}
		s = src.source()
		s.Head = nil
		if _, err := newColdPublication(s); !errors.Is(err, errColdPort) {
			t.Fatalf("missing head: %v", err)
		}
	})

	t.Run("start-never-waits-on-blocked-probe", func(t *testing.T) {
		src := &coldSourceFake{head: a}
		entered := make(chan struct{})
		src.probe = func(ctx context.Context, _ fleetinstall.PremeasureIdentity) error {
			close(entered)
			<-ctx.Done()
			return ctx.Err()
		}
		life, err := newColdPublication(src.source())
		if err != nil {
			t.Fatal(err)
		}
		started := make(chan error, 1)
		go func() { started <- life.Start(t.Context()) }()
		select {
		case err := <-started:
			if err != nil {
				t.Fatalf("start: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("start waited on a blocked remote probe")
		}
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatal("worker never reached the probe")
		}
		if err := life.Start(t.Context()); err == nil {
			t.Fatal("second start accepted")
		}
		life.Cancel()
		joinCtx, stop := context.WithTimeout(t.Context(), 5*time.Second)
		defer stop()
		if err := life.Join(joinCtx); err != nil {
			t.Fatalf("join after cancel did not stop the worker: %v", err)
		}
	})

	t.Run("join-refused-before-cancel", func(t *testing.T) {
		src := &coldSourceFake{head: a}
		life, err := newColdPublication(src.source())
		if err != nil {
			t.Fatal(err)
		}
		if err := life.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
		joinCtx, stop := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer stop()
		if err := life.Join(joinCtx); err == nil {
			t.Fatal("join accepted while the lifetime was still running")
		}
		life.Cancel()
		if err := life.Join(t.Context()); err != nil {
			t.Fatalf("join after cancel: %v", err)
		}
	})

	t.Run("stale-generation-never-replaces-current", func(t *testing.T) {
		src := &coldSourceFake{head: a}
		entered := make(chan struct{})
		gate := make(chan struct{})
		var once sync.Once
		src.probe = func(_ context.Context, id fleetinstall.PremeasureIdentity) error {
			if id.Generation == a.Generation {
				once.Do(func() { close(entered) })
				<-gate
			}
			return nil
		}
		life, err := newColdPublication(src.source())
		if err != nil {
			t.Fatal(err)
		}
		staleDone := make(chan error, 1)
		go func() { staleDone <- life.Refresh(t.Context()) }()
		<-entered

		// Generation b moves in and is installed while the probe for a is blocked.
		src.setHead(b)
		if err := life.Refresh(t.Context()); err != nil {
			t.Fatalf("refresh to b: %v", err)
		}
		// The journal flips back to a before the stale probe returns. Its
		// earlier refresh must still lose to the newer installed generation.
		src.setHead(a)
		close(gate)
		if err := <-staleDone; !errors.Is(err, errColdStale) {
			t.Fatalf("stale refresh: %v", err)
		}
		if _, err := life.Acquire(t.Context(), a); !errors.Is(err, errColdGeneration) {
			t.Fatalf("stale generation acquired: %v", err)
		}
		release, err := life.Acquire(t.Context(), b)
		if err != nil {
			t.Fatalf("current generation refused: %v", err)
		}
		release()
		life.Cancel()
		if err := life.Join(t.Context()); err != nil {
			t.Fatalf("join: %v", err)
		}
	})

	t.Run("held-generation-survives-replacement", func(t *testing.T) {
		src := &coldSourceFake{head: a}
		life, err := newColdPublication(src.source())
		if err != nil {
			t.Fatal(err)
		}
		if err := life.Refresh(t.Context()); err != nil {
			t.Fatalf("refresh to a: %v", err)
		}
		releaseA, err := life.Acquire(t.Context(), a)
		if err != nil {
			t.Fatalf("acquire a: %v", err)
		}
		src.setHead(b)
		if err := life.Refresh(t.Context()); err != nil {
			t.Fatalf("refresh to b: %v", err)
		}
		if _, err := life.Acquire(t.Context(), a); !errors.Is(err, errColdGeneration) {
			t.Fatalf("replaced generation acquired: %v", err)
		}
		releaseB, err := life.Acquire(t.Context(), b)
		if err != nil {
			t.Fatalf("acquire b: %v", err)
		}
		life.Cancel()
		if _, err := life.Acquire(t.Context(), b); err == nil {
			t.Fatal("acquire accepted after cancel")
		}
		if err := life.Refresh(t.Context()); err == nil {
			t.Fatal("refresh accepted after cancel")
		}
		joinCtx, stop := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer stop()
		if err := life.Join(joinCtx); err == nil {
			t.Fatal("join returned while holds were live")
		}
		releaseA()
		releaseB()
		releaseB()
		if err := life.Join(t.Context()); err != nil {
			t.Fatalf("join after releases: %v", err)
		}
	})
}

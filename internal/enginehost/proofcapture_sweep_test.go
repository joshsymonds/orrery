package enginehost

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// sweepLedger is the store a retired-proof sweep and a restart's Resume read in these tests. It holds the running captures, the
// captures whose work end is unrecorded, the proof attempts each capture belongs to, and the ends written. It refuses an end of
// a capture that is not retired or is already ended, as the store does, and it fails the first retiredFail checks and endFail
// writes with a transient error. block, when set, holds each end until it is closed. Every other call fails.
type sweepLedger struct {
	CaptureStore
	mu          sync.Mutex
	running     []store.Capture
	unrecorded  []store.Capture
	retired     map[string]bool
	ended       map[string]store.EvidenceCapture
	workEnds    []string
	endWrites   int
	retiredFail int
	endFail     int
	block       chan struct{}
	// recorded receives the id of each capture whose work end is recorded, so a test waits for its drive to finish.
	recorded chan string
}

func newSweepLedger(retired map[string]bool, running ...store.Capture) *sweepLedger {
	return &sweepLedger{
		running: running, retired: retired, ended: map[string]store.EvidenceCapture{}, recorded: make(chan string, 16),
	}
}

func (l *sweepLedger) RunningCaptures(context.Context) ([]store.Capture, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.running), nil
}

func (l *sweepLedger) UnrecordedCaptureEnds(context.Context) ([]store.Capture, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.unrecorded), nil
}

func (l *sweepLedger) ProofOwnsCapture(_ context.Context, id string) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	_, owned := l.retired[id]
	return owned, nil
}

func (l *sweepLedger) ProofCaptureRetired(_ context.Context, id string) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.retiredFail > 0 {
		l.retiredFail--
		return false, errors.New("database is locked")
	}
	return l.retired[id], nil
}

func (l *sweepLedger) EndRetiredProofCapture(
	_ context.Context, id string, end store.EvidenceCapture,
) ([]store.EvidenceRun, error) {
	if l.block != nil {
		<-l.block
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.endWrites++
	if l.endFail > 0 {
		l.endFail--
		return nil, errors.New("database is locked")
	}
	if _, done := l.ended[id]; done || !l.retired[id] {
		return nil, proof.ErrStale
	}
	l.ended[id] = end
	l.running = slices.DeleteFunc(l.running, func(c store.Capture) bool { return c.ID == id })
	return nil, nil
}

func (l *sweepLedger) RecordWorkEnd(_ context.Context, _, work string, _ time.Time) error {
	l.mu.Lock()
	l.workEnds = append(l.workEnds, work)
	l.mu.Unlock()
	l.recorded <- work
	return nil
}

// Epic and EpicHost fail: a retired capture with no grant needs neither, and retireWorktree only logs their failure.
func (*sweepLedger) Epic(context.Context, string) (store.ChangeRow, error) {
	return store.ChangeRow{}, errors.New("epic not stored in this test")
}

func (*sweepLedger) EpicHost(context.Context, string) (string, error) {
	return "", errors.New("epic host not stored in this test")
}

// sweepCapture returns a running capture with no grant, of the proof attempt named by id.
func sweepCapture(id string) store.Capture {
	return store.Capture{ID: id, Epic: "one", Repository: "repo", Commit: "abc", Created: commandTestTime()}
}

// immediateTimer fires at once, so a store write the fake refuses is tried again without a wait.
func immediateTimer(time.Duration) (<-chan time.Time, func() bool) {
	ticks := make(chan time.Time, 1)
	ticks <- commandTestTime()
	return ticks, func() bool { return false }
}

// drained runs act over a Captures on ledger, waits until want captures have their work end recorded, then closes it. Close
// cancels a drive still under way, which a shutdown does and which leaves its capture for the next sweep, so a test waits for
// the work ends its drives record before it closes.
func drained(t *testing.T, ledger *sweepLedger, want int, act func(*Captures) error) error {
	t.Helper()
	c := NewCaptures(CapturesConfig{Store: ledger, Now: commandTestTime, NewTimer: immediateTimer})
	err := act(c)
	guard, stop := waittest.Guard(t)
	defer stop()
	for range want {
		select {
		case <-ledger.recorded:
		case <-guard:
			t.Fatalf("drive did not record the work end of %d capture(s)", want)
		}
	}
	c.Close()
	return err
}

// TestRetiredProofSweep checks the retirement sweep, which ends a running capture whose proof attempt retired. It runs on the
// proof recovery's path as well as at a restart, so it must hold when a restart's Resume runs alongside it, and a failure to
// check or to end a capture must leave that capture running for the next sweep.
func TestRetiredProofSweep(t *testing.T) {
	t.Parallel()
	t.Run("sweep ends a retired capture and leaves a live one", func(t *testing.T) {
		t.Parallel()
		ledger := newSweepLedger(map[string]bool{"retired": true, "live": false},
			sweepCapture("retired"), sweepCapture("live"))
		if err := drained(
			t,
			ledger,
			1,
			func(c *Captures) error { return c.SweepRetiredProofs(t.Context()) },
		); err != nil {
			t.Fatal(err)
		}
		if _, ok := ledger.ended["retired"]; !ok || len(ledger.ended) != 1 {
			t.Fatalf("ends = %+v, want only the retired capture ended", ledger.ended)
		}
		if !slices.Equal(ledger.workEnds, []string{"retired"}) {
			t.Fatalf("work ends = %v, want the retired capture's", ledger.workEnds)
		}
	})
	t.Run("transient check failure leaves the capture for the next sweep", func(t *testing.T) {
		t.Parallel()
		ledger := newSweepLedger(map[string]bool{"retired": true}, sweepCapture("retired"))
		ledger.retiredFail = 1
		err := drained(t, ledger, 0, func(c *Captures) error { return c.SweepRetiredProofs(t.Context()) })
		if err == nil {
			t.Fatal("sweep ignored a failed retirement check")
		}
		if len(ledger.ended) != 0 || len(ledger.workEnds) != 0 {
			t.Fatalf("capture ended on a failed check: ends %+v, work ends %v", ledger.ended, ledger.workEnds)
		}
		if err = drained(
			t,
			ledger,
			1,
			func(c *Captures) error { return c.SweepRetiredProofs(t.Context()) },
		); err != nil {
			t.Fatal(err)
		}
		if _, ok := ledger.ended["retired"]; !ok {
			t.Fatalf("next sweep left the retired capture unended: %+v", ledger.ended)
		}
	})
	t.Run("refused end is written again until the store takes it", func(t *testing.T) {
		t.Parallel()
		ledger := newSweepLedger(map[string]bool{"retired": true}, sweepCapture("retired"))
		ledger.endFail = 2
		if err := drained(
			t,
			ledger,
			1,
			func(c *Captures) error { return c.SweepRetiredProofs(t.Context()) },
		); err != nil {
			t.Fatal(err)
		}
		if _, ok := ledger.ended["retired"]; !ok || !slices.Equal(ledger.workEnds, []string{"retired"}) {
			t.Fatalf("refused end was not kept: ends %+v, work ends %v", ledger.ended, ledger.workEnds)
		}
	})
	t.Run("sweep and resume together end a retired capture once", func(t *testing.T) {
		t.Parallel()
		ledger := newSweepLedger(map[string]bool{"retired": true}, sweepCapture("retired"))
		err := drained(t, ledger, 1, func(c *Captures) error {
			var wg sync.WaitGroup
			var sweepErr, resumeErr error
			wg.Go(func() { sweepErr = c.SweepRetiredProofs(t.Context()) })
			wg.Go(func() { resumeErr = c.Resume(t.Context()) })
			wg.Wait()
			return errors.Join(sweepErr, resumeErr)
		})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(ledger.workEnds, []string{"retired"}) {
			t.Fatalf("work ends = %v, want the retired capture's once", ledger.workEnds)
		}
	})
	t.Run("resume does not wait for a retired capture's end", func(t *testing.T) {
		t.Parallel()
		ledger := newSweepLedger(map[string]bool{"retired": true}, sweepCapture("retired"))
		ledger.block = make(chan struct{})
		c := NewCaptures(CapturesConfig{Store: ledger, Now: commandTestTime, NewTimer: immediateTimer})
		guard, stop := waittest.Guard(t)
		defer stop()
		resumed := make(chan error, 1)
		go func() { resumed <- c.Resume(t.Context()) }()
		select {
		case err := <-resumed:
			if err != nil {
				t.Fatal(err)
			}
		case <-guard:
			t.Fatal("resume waited for a retired capture's end, which blocks startup on its remote stop")
		}
		close(ledger.block)
		c.Close()
	})
	t.Run("unrecorded work end of a retired capture is recorded on restart", func(t *testing.T) {
		t.Parallel()
		ended := sweepCapture("retired")
		ended.Ended = commandTestTime()
		ended.NotCaptured = captureRetiredProof
		ledger := newSweepLedger(map[string]bool{"retired": true})
		ledger.unrecorded = []store.Capture{ended}
		if err := drained(t, ledger, 1, func(c *Captures) error { return c.Resume(t.Context()) }); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(ledger.workEnds, []string{"retired"}) {
			t.Fatalf("work ends = %v, want the retired capture's recorded on restart", ledger.workEnds)
		}
		if len(ledger.ended) != 0 {
			t.Fatalf("a capture already ended was ended again: %+v", ledger.ended)
		}
	})
	t.Run("unrecorded work end of a proof capture that did not retire is left alone", func(t *testing.T) {
		t.Parallel()
		ended := sweepCapture("succeeded")
		ended.Ended = commandTestTime()
		ledger := newSweepLedger(map[string]bool{"succeeded": true})
		ledger.unrecorded = []store.Capture{ended}
		if err := drained(t, ledger, 0, func(c *Captures) error { return c.Resume(t.Context()) }); err != nil {
			t.Fatal(err)
		}
		if len(ledger.workEnds) != 0 {
			t.Fatalf("work end recorded for a capture the retirement sweep did not end: %v", ledger.workEnds)
		}
	})
}

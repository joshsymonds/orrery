package enginehost

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// retiredProofLedger is the store a restart's Resume reads in these tests: the running captures it is given, each owned by a proof
// attempt that retired or is still live, and the ends written for them. Every other call fails.
type retiredProofLedger struct {
	CaptureStore
	running  []store.Capture
	retired  map[string]bool
	ends     map[string]store.EvidenceCapture
	workEnds []string
	plain    []string
	// ownsErr and retiredErr fail the ownership and retirement checks, endErr fails each retired end, and moved is the briefs
	// an end that lands returns. attempted, when set, receives a signal at each retired end, so a test waits for a drive's try.
	ownsErr    error
	retiredErr error
	endErr     error
	moved      []store.EvidenceRun
	attempted  chan struct{}
}

func (*retiredProofLedger) UnrecordedCaptureEnds(context.Context) ([]store.Capture, error) {
	return nil, nil
}

func (l *retiredProofLedger) RunningCaptures(context.Context) ([]store.Capture, error) {
	return l.running, nil
}

func (l *retiredProofLedger) ProofOwnsCapture(_ context.Context, id string) (bool, error) {
	if l.ownsErr != nil {
		return false, l.ownsErr
	}
	_, owned := l.retired[id]
	return owned, nil
}

func (l *retiredProofLedger) ProofCaptureRetired(_ context.Context, id string) (bool, error) {
	if l.retiredErr != nil {
		return false, l.retiredErr
	}
	return l.retired[id], nil
}

func (l *retiredProofLedger) EndRetiredProofCapture(
	_ context.Context, id string, end store.EvidenceCapture,
) ([]store.EvidenceRun, error) {
	if l.attempted != nil {
		select {
		case l.attempted <- struct{}{}:
		default:
		}
	}
	if l.endErr != nil {
		return nil, l.endErr
	}
	l.ends[id] = end
	return l.moved, nil
}

func (l *retiredProofLedger) RecordCaptureEnd(_ context.Context, id string, _ store.EvidenceCapture) error {
	l.plain = append(l.plain, id)
	return nil
}

func (l *retiredProofLedger) RecordWorkEnd(_ context.Context, _, work string, _ time.Time) error {
	l.workEnds = append(l.workEnds, work)
	return nil
}

// Epic and EpicHost fail: a capture with a grant needs its holder's host, which these tests cannot reach.
func (*retiredProofLedger) Epic(context.Context, string) (store.ChangeRow, error) {
	return store.ChangeRow{}, errors.New("epic not stored in this test")
}

func (*retiredProofLedger) EpicHost(context.Context, string) (string, error) {
	return "", errors.New("epic host not stored in this test")
}

// TestRetiredProofCaptureResume checks what a restart does with a running capture that a proof attempt owns. A capture whose attempt
// retired is ended not captured and not driven again, and a live one is left alone. A capture with a grant whose holder cannot be
// reached is left unended, so the next restart can stop the holder.
func TestRetiredProofCaptureResume(t *testing.T) {
	t.Parallel()
	created := commandTestTime()
	capture := func(id, grant string) store.Capture {
		return store.Capture{
			ID: id, Epic: "one", Repository: "repo", Commit: "abc", Created: created, Grant: grant,
		}
	}
	resume := func(t *testing.T, ledger *retiredProofLedger) error {
		t.Helper()
		c := NewCaptures(CapturesConfig{Store: ledger, Now: commandTestTime})
		defer c.Close()
		return c.Resume(t.Context())
	}
	t.Run("retired capture ends not captured and is not driven", func(t *testing.T) {
		t.Parallel()
		ledger := &retiredProofLedger{
			running: []store.Capture{capture("retired", "")},
			retired: map[string]bool{"retired": true},
			ends:    map[string]store.EvidenceCapture{},
		}
		if err := resume(t, ledger); err != nil {
			t.Fatal(err)
		}
		end, ok := ledger.ends["retired"]
		if !ok || end.NotCaptured != captureRetiredProof {
			t.Fatalf("ends = %+v, want retired capture ended with captureRetiredProof", ledger.ends)
		}
		if len(ledger.plain) != 0 || len(ledger.workEnds) != 1 || ledger.workEnds[0] != "retired" {
			t.Fatalf("plain ends %v, work ends %v", ledger.plain, ledger.workEnds)
		}
	})
	t.Run("live capture is left alone", func(t *testing.T) {
		t.Parallel()
		ledger := &retiredProofLedger{
			running: []store.Capture{capture("live", "")},
			retired: map[string]bool{"live": false},
			ends:    map[string]store.EvidenceCapture{},
		}
		if err := resume(t, ledger); err != nil {
			t.Fatal(err)
		}
		if len(ledger.ends) != 0 || len(ledger.workEnds) != 0 || len(ledger.plain) != 0 {
			t.Fatalf(
				"live capture touched: ends %+v, plain %v, work ends %v",
				ledger.ends,
				ledger.plain,
				ledger.workEnds,
			)
		}
	})
	t.Run("retired capture with an unreachable holder stays for the next restart", func(t *testing.T) {
		t.Parallel()
		ledger := &retiredProofLedger{
			running: []store.Capture{capture("held", "grant-1")},
			retired: map[string]bool{"held": true},
			ends:    map[string]store.EvidenceCapture{},
		}
		if err := resume(t, ledger); err == nil {
			t.Fatal("resume succeeded without reaching the holder of a granted capture")
		}
		if len(ledger.ends) != 0 || len(ledger.workEnds) != 0 {
			t.Fatalf(
				"held capture ended before its holder stopped: ends %+v, work ends %v",
				ledger.ends,
				ledger.workEnds,
			)
		}
	})
	t.Run("failed retirement check fails the restart and leaves the capture running", func(t *testing.T) {
		t.Parallel()
		ledger := &retiredProofLedger{
			running:    []store.Capture{capture("retired", "")},
			retired:    map[string]bool{"retired": true},
			ends:       map[string]store.EvidenceCapture{},
			retiredErr: errors.New("database is locked"),
		}
		if err := resume(t, ledger); !errors.Is(err, ledger.retiredErr) {
			t.Fatalf("resume error = %v, want the failed retirement check", err)
		}
		if len(ledger.ends) != 0 || len(ledger.plain) != 0 || len(ledger.workEnds) != 0 {
			t.Fatalf(
				"capture ended on a failed check: ends %+v, plain %v, work ends %v",
				ledger.ends,
				ledger.plain,
				ledger.workEnds,
			)
		}
	})
	t.Run("failed ownership check fails the restart and leaves the capture running", func(t *testing.T) {
		t.Parallel()
		ledger := &retiredProofLedger{
			running: []store.Capture{capture("unknown", "")},
			retired: map[string]bool{},
			ends:    map[string]store.EvidenceCapture{},
			ownsErr: errors.New("database is locked"),
		}
		if err := resume(t, ledger); !errors.Is(err, ledger.ownsErr) {
			t.Fatalf("resume error = %v, want the failed ownership check", err)
		}
		if len(ledger.ends) != 0 || len(ledger.plain) != 0 || len(ledger.workEnds) != 0 {
			t.Fatalf(
				"capture of unknown owner ended: ends %+v, plain %v, work ends %v",
				ledger.ends,
				ledger.plain,
				ledger.workEnds,
			)
		}
	})
	t.Run("failed retired end leaves the capture running for the next sweep", func(t *testing.T) {
		t.Parallel()
		ledger := &retiredProofLedger{
			running:   []store.Capture{capture("retired", "")},
			retired:   map[string]bool{"retired": true},
			ends:      map[string]store.EvidenceCapture{},
			endErr:    errors.New("database is locked"),
			attempted: make(chan struct{}, 1),
		}
		c := NewCaptures(CapturesConfig{Store: ledger, Now: commandTestTime})
		if err := c.Resume(t.Context()); err != nil {
			t.Fatal(err)
		}
		guard, stop := waittest.Guard(t)
		defer stop()
		select {
		case <-ledger.attempted:
		case <-guard:
			t.Fatal("retired capture's end was never attempted")
		}
		c.Close()
		if len(ledger.ends) != 0 || len(ledger.plain) != 0 || len(ledger.workEnds) != 0 {
			t.Fatalf(
				"capture ended on a failed end: ends %+v, plain %v, work ends %v",
				ledger.ends,
				ledger.plain,
				ledger.workEnds,
			)
		}
	})
	t.Run("briefs moved by a retired capture's end do not change its end", func(t *testing.T) {
		t.Parallel()
		ledger := &retiredProofLedger{
			running: []store.Capture{capture("retired", "")},
			retired: map[string]bool{"retired": true},
			ends:    map[string]store.EvidenceCapture{},
			moved:   []store.EvidenceRun{{ID: "run-1", Item: "brief-1", NotCaptured: captureRetiredProof}},
		}
		if err := resume(t, ledger); err != nil {
			t.Fatal(err)
		}
		end, ok := ledger.ends["retired"]
		if !ok || end.NotCaptured != captureRetiredProof {
			t.Fatalf("ends = %+v, want retired capture ended with captureRetiredProof", ledger.ends)
		}
		if len(ledger.plain) != 0 || len(ledger.workEnds) != 1 || ledger.workEnds[0] != "retired" {
			t.Fatalf("plain ends %v, work ends %v", ledger.plain, ledger.workEnds)
		}
	})
}

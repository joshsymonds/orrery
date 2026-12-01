package enginehost

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// wardenCancelReason is the reason the warden gives when it cancels a capture in the cancel test.
const wardenCancelReason = "the gate's budget is spent"

// cancelSettler is the CaptureBriefs of the cancel test. It records each capture it is asked to settle, in order, and then
// settles it through next, the Evidence that settles the briefs for real.
type cancelSettler struct {
	next    CaptureBriefs
	mu      sync.Mutex
	settled []store.Capture
}

// Settle records capture as settled, and settles it through next.
func (s *cancelSettler) Settle(ctx context.Context, capture store.Capture) error {
	s.mu.Lock()
	s.settled = append(s.settled, capture)
	s.mu.Unlock()
	return s.next.Settle(ctx, capture)
}

// captures returns the captures Settle was asked to settle, in order.
func (s *cancelSettler) captures() []store.Capture {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.settled)
}

// cancelSettled returns the capture with id that s was asked to settle, failing the test when it was not asked.
func cancelSettled(t *testing.T, s *cancelSettler, id string) store.Capture {
	t.Helper()
	for _, capture := range s.captures() {
		if capture.ID == id {
			return capture
		}
	}
	t.Fatalf("Settle was not asked to settle capture %s; it was asked for %+v", id, s.captures())
	return store.Capture{}
}

// cancelBriefWaiting checks that brief id is waiting with no gatherer, as Settle leaves a brief that the cancelled capture
// answered, and that the epic's gatherer was woken once for it.
func cancelBriefWaiting(t *testing.T, st captureTestStore, gatherers *evidenceBriefGatherers, id string) {
	t.Helper()
	run, err := st.EvidenceRun(t.Context(), id)
	if err != nil || run.State != store.RunWaiting || run.Gatherer != "" {
		t.Fatalf("brief %s after the cancel = state %q gatherer %q, %v; want waiting with no gatherer",
			id, run.State, run.Gatherer, err)
	}
	if woken := gatherers.woken(); !slices.Equal(woken, []string{captureTestEpic}) {
		t.Fatalf("gatherers woken = %v, want the epic's gatherer woken once", woken)
	}
}

// cancelUnderWay reports whether c drives the capture id.
func cancelUnderWay(c *Captures, id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, driven := c.cancels[id]
	return driven
}

// cancelRefused checks that Cancel refuses the capture id, which is not under way on c, with ErrCaptureNotUnderWay.
func cancelRefused(t *testing.T, c *Captures, id string) {
	t.Helper()
	if err := c.Cancel(t.Context(), id, wardenCancelReason); !errors.Is(err, ErrCaptureNotUnderWay) {
		t.Fatalf("Cancel of capture %s that is not under way = %v, want ErrCaptureNotUnderWay", id, err)
	}
}

// TestWardenChoiceCarriedOutCancelCapture has the warden cancel a capture in two places. In the queued subtest the capture waits
// for its turn behind a running capture at its commit, and never launches its gate. In the running subtest the capture's gate
// runs, and is stopped. In each, the capture ends as cancelled with the warden's reason recorded as its NotCaptured, and Settle
// is given it: its brief goes back to waiting with no gatherer and the epic's gatherer is woken, through the real Evidence.
// The step that asked for the capture is told it ended. Cancel then refuses a capture that is not under way. No clock is waited
// on: each wait is for the state the test is checking.
func TestWardenChoiceCarriedOutCancelCapture(t *testing.T) {
	t.Parallel()
	cancelled := store.NotCapturedWardenCancel + wardenCancelReason

	t.Run("queued", func(t *testing.T) {
		t.Parallel()
		repo, head := captureTestRepo(t)
		st := captureTestStore{Store: epicTestStore(t)}
		briefs := captureTestSeed(t, st, repo, head, 60, 60)
		rig := captureTestNewRig(t, st, "")
		gatherers := &evidenceBriefGatherers{}
		ev, _ := evidenceBriefNew(t, st.Store, &evidenceRunSteps{}, gatherers)
		settler := &cancelSettler{next: ev}
		rig.briefs = settler
		c := rig.captures(t)
		hostName, err := st.EpicHost(t.Context(), captureTestEpic)
		if err != nil {
			t.Fatalf("EpicHost: %v", err)
		}
		key := captureTurnKey{host: hostName, repository: repo, commit: head}
		dir := t.TempDir()
		release := filepath.Join(dir, "release")
		held := filepath.Join(dir, "held")
		queuedRan := filepath.Join(dir, "queued-ran")
		turnsFIFO(t, release)

		// The first capture takes the turn in the worktree at head, and holds it until the test releases it.
		first, err := c.Capture(t.Context(), captureTestStep, CaptureArgs{
			Commit: head,
			Argv:   []string{"/bin/sh", "-c", "echo held > " + held + "; read _ < " + release + "; echo first"},
			Briefs: briefs[:1],
		})
		if err != nil {
			t.Fatalf("Capture first: %v", err)
		}
		waittest.UntilIdle(t, c.workFinished, "the first capture holds the turn", func() bool {
			_, statErr := os.Stat(held)
			return statErr == nil
		})

		// The second capture queues for the turn behind the first. Its gate would write queuedRan once it ran.
		second, err := c.Capture(t.Context(), captureTestStep, CaptureArgs{
			Commit: head,
			Argv:   []string{"/bin/sh", "-c", "echo ran > " + queuedRan},
			Briefs: briefs[1:],
		})
		if err != nil {
			t.Fatalf("Capture second: %v", err)
		}
		waittest.UntilIdle(t, c.workFinished, "the second capture queues for the turn", func() bool {
			return turnsWaiting(c, key) == 1
		})

		if err = c.Cancel(t.Context(), second.ID, wardenCancelReason); err != nil {
			t.Fatalf("Cancel of the queued capture: %v", err)
		}
		got := captureTestDelivered(t, c, rig.deliveries, 1)
		if len(got) != 1 || got[0].ID != captureTestStep || got[0].PromptID != captureEventPrefix+second.ID ||
			!strings.Contains(got[0].Text, "not captured: "+cancelled+"\n") {
			t.Fatalf("delivered = %+v, want one block to %s for the cancelled capture, not captured %q",
				got, captureTestStep, cancelled)
		}
		stored := captureTestStored(t, st, second.ID)
		if stored.State != "ended" || stored.NotCaptured != cancelled {
			t.Fatalf("stored queued capture = state %q not captured %q, want ended, not captured %q",
				stored.State, stored.NotCaptured, cancelled)
		}
		if settled := cancelSettled(t, settler, second.ID); settled.NotCaptured != cancelled {
			t.Fatalf("settled capture not captured %q, want %q", settled.NotCaptured, cancelled)
		}
		cancelBriefWaiting(t, st, gatherers, briefs[1])
		waittest.Until(t, nil, "the cancelled capture's drive finishes", func() bool {
			return !cancelUnderWay(c, second.ID)
		})
		cancelRefused(t, c, second.ID)
		cancelRefused(t, c, "no-such-capture")

		// Releasing the first capture ends it alone: the cancelled capture never ran its gate.
		turnsRelease(t, release)
		got = captureTestDelivered(t, c, rig.deliveries, 2)
		if len(got) != 2 || got[1].PromptID != captureEventPrefix+first.ID ||
			!strings.Contains(got[1].Text, "exit: 0\n") || !strings.Contains(got[1].Text, "not captured: none\n") {
			t.Fatalf(
				"delivered after the release = %+v, want the first capture's block with exit 0 and nothing not captured",
				got,
			)
		}
		if _, statErr := os.Stat(queuedRan); !errors.Is(statErr, fs.ErrNotExist) {
			t.Fatalf("the cancelled capture's gate ran: %v, want it never launched", statErr)
		}
	})

	t.Run("running", func(t *testing.T) {
		t.Parallel()
		repo, head := captureTestRepo(t)
		st := captureTestStore{Store: epicTestStore(t)}
		briefs := captureTestSeed(t, st, repo, head, 60)
		rig := captureTestNewRig(t, st, "")
		gatherers := &evidenceBriefGatherers{}
		ev, _ := evidenceBriefNew(t, st.Store, &evidenceRunSteps{}, gatherers)
		settler := &cancelSettler{next: ev}
		rig.briefs = settler
		c := rig.captures(t)
		dir := t.TempDir()
		pidFile := filepath.Join(dir, "gate.pid")
		release := filepath.Join(dir, "release")
		turnsFIFO(t, release)

		// The gate writes its pid, then blocks on the fifo, which the test never releases: only the cancel ends it.
		capture, err := c.Capture(t.Context(), captureTestStep, CaptureArgs{
			Commit: head,
			Argv:   []string{"/bin/sh", "-c", "echo $$ > " + pidFile + "; read _ < " + release},
			Briefs: briefs,
		})
		if err != nil {
			t.Fatalf("Capture: %v", err)
		}
		waittest.UntilIdle(t, c.workFinished, "the gate to start", func() bool {
			_, ok := stepCtlGatePid(pidFile)
			return ok
		})
		pid, _ := stepCtlGatePid(pidFile)

		if err = c.Cancel(t.Context(), capture.ID, wardenCancelReason); err != nil {
			t.Fatalf("Cancel of the running capture: %v", err)
		}
		got := captureTestDelivered(t, c, rig.deliveries, 1)
		if len(got) != 1 || got[0].ID != captureTestStep || got[0].PromptID != captureEventPrefix+capture.ID ||
			!strings.Contains(got[0].Text, "not captured: "+cancelled+"\n") {
			t.Fatalf("delivered = %+v, want one block to %s for the cancelled capture, not captured %q",
				got, captureTestStep, cancelled)
		}
		gateWaitGone(t, pid)
		holder := holderDir(t, rig.gateRoot, "evidence-"+capture.ID)
		if _, statErr := os.Stat(holder); !errors.Is(statErr, fs.ErrNotExist) {
			t.Fatalf("holder %s after the cancel: %v, want the stopped gate's holder cleared", holder, statErr)
		}
		stored := captureTestStored(t, st, capture.ID)
		if stored.State != "ended" || stored.NotCaptured != cancelled {
			t.Fatalf("stored running capture = state %q not captured %q, want ended, not captured %q",
				stored.State, stored.NotCaptured, cancelled)
		}
		if settled := cancelSettled(t, settler, capture.ID); settled.NotCaptured != cancelled {
			t.Fatalf("settled capture not captured %q, want %q", settled.NotCaptured, cancelled)
		}
		cancelBriefWaiting(t, st, gatherers, briefs[0])
		waittest.Until(t, nil, "the cancelled capture's drive finishes", func() bool {
			return !cancelUnderWay(c, capture.ID)
		})
		cancelRefused(t, c, capture.ID)
		cancelRefused(t, c, "no-such-capture")
	})
}

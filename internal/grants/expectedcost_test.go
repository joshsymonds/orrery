package grants

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/pools"
	"github.com/joshsymonds/orrery/internal/store"
)

// expectProject is the project the expectation tests run their requests and runs in.
const expectProject = "orrery"

// expectFunc is the type of a broker's Expect.
type expectFunc = func(ctx context.Context, project, epic, task string, kind Kind, argv []string) (Expectation, error)

// expectCall is one call a broker makes to its Expect: the project, epic, task, kind and argv it asks about.
type expectCall struct {
	project string
	epic    string
	task    string
	kind    Kind
	argv    []string
}

// expectFromStore returns an Expect that reads the expectation from s the way orreryd's gateExpect does, and appends
// each call it receives to calls.
func expectFromStore(s *store.Store, calls *[]expectCall) expectFunc {
	return func(ctx context.Context, project, epic, task string, kind Kind, argv []string) (Expectation, error) {
		*calls = append(*calls, expectCall{project: project, epic: epic, task: task, kind: kind, argv: argv})
		size, err := s.CommandSize(ctx, project, epic, task, argv)
		if err != nil {
			return Expectation{}, err
		}
		if !size.Measured {
			return Expectation{Machine: size.Machine}, nil
		}
		return Expectation{
			PeakBytes: size.PeakBytes, CPUUsec: size.CPUUsec, RunUsec: size.RunUsec, WorkUsec: size.WorkUsec,
			Measured: true, Machine: size.Machine,
		}, nil
	}
}

// expectRun records in s's ledger of gate runs a run of argv in expectProject, of kind, that measured cost and held
// none of its time, and was killed or not, and ended offset seconds after fixedNow.
func expectRun(t *testing.T, s *store.Store, kind Kind, argv []string, cost store.GateCost, killed bool, offset int64) {
	t.Helper()
	idle, held := 50.0, int64(0)
	if _, err := s.RecordProcessRun(t.Context(), store.ProcessRun{
		Kind: string(kind), Repository: expectProject, Argv: argv, Cost: &cost, Killed: &killed,
		Ended:         fixedNow().Add(time.Duration(offset) * time.Second),
		HostLoadStart: &idle, HostLoadEnd: &idle, HeldUsec: &held,
	}); err != nil {
		t.Fatalf("RecordProcessRun %s %v: %v", kind, argv, err)
	}
}

// lockedLog is a log that the broker's goroutines may write to while the test reads it.
type lockedLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

// Write appends p to the log.
func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

// String returns the log so far.
func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// newExpectingBroker returns a broker over s whose Expect is expect and whose warnings go to logs, closed when the test
// ends.
func newExpectingBroker(t *testing.T, s *store.Store, expect expectFunc, logs io.Writer) *Broker {
	t.Helper()
	b := NewBroker(Config{
		Host: testHost, Store: s, Environ: commandEnv(), Now: fixedNow, Expect: expect,
		Logger: slog.New(slog.NewTextHandler(logs, nil)),
	})
	t.Cleanup(b.Close)
	return b
}

// expectRequest asks for one member of def for expectProject, for a request of kind whose command is argv.
func expectRequest(def pools.Pool, kind Kind, argv []string) Request {
	req := request(expectProject, def, 1)
	req.Kind = kind
	req.Command = argv
	return req
}

// expectGranted starts req on b and returns the grant its call receives. The grant lasts until the test ends.
func expectGranted(t *testing.T, b *Broker, req Request) *Grant {
	t.Helper()
	c := start(t.Context(), b, req)
	c.next(t)
	grant := c.next(t).Grant
	if grant == nil {
		t.Fatalf("request of project %s got no grant", req.Project)
	}
	return grant
}

// TestExpectedCostMeasuredRequestCarriesArgvProjectAndKind checks that a request is expected through its own project,
// epic, task, kind and argv, and that its grant holds the measured cost of that command.
func TestExpectedCostMeasuredRequestCarriesArgvProjectAndKind(t *testing.T) {
	s := openStore(t)
	argv := []string{"go", "test", "./..."}
	expectRun(t, s, KindCapture, argv, store.GateCost{CPUUsec: 3_000_000, PeakBytes: 300}, false, 100)
	var calls []expectCall
	b := newExpectingBroker(t, s, expectFromStore(s, &calls), io.Discard)
	p := awakePool(t, "p", 1, "m1")

	req := expectRequest(p, KindCapture, argv)
	req.Epic, req.Task = "orrery-1/fit", "T3"
	grant := expectGranted(t, b, req)
	want := expectCall{project: expectProject, epic: "orrery-1/fit", task: "T3", kind: KindCapture, argv: argv}
	if len(calls) != 1 || calls[0].project != want.project || calls[0].epic != want.epic ||
		calls[0].task != want.task || calls[0].kind != want.kind || !slices.Equal(calls[0].argv, want.argv) {
		t.Fatalf("Expect calls = %+v, want one call for %+v", calls, want)
	}
	if got := (Expectation{CPUUsec: 3_000_000, PeakBytes: 300, Measured: true}); grant.Expected != got {
		t.Fatalf("grant expected %+v, want %+v", grant.Expected, got)
	}
}

// TestExpectedCostMeasuredLatestRunSetsExpectation checks that a request which queues is expected at the latest run of
// its command, on its waiting view and then on its grant, and that Expect is read once, as the request queues.
func TestExpectedCostMeasuredLatestRunSetsExpectation(t *testing.T) {
	s := openStore(t)
	argv := []string{"make", "check"}
	expectRun(t, s, KindNodeCheck, argv, store.GateCost{CPUUsec: 1_000_000, PeakBytes: 100}, false, 100)
	expectRun(t, s, KindNodeCheck, argv, store.GateCost{CPUUsec: 5_000_000, PeakBytes: 500}, false, 200)
	var calls []expectCall
	b := newExpectingBroker(t, s, expectFromStore(s, &calls), io.Discard)
	p := awakePool(t, "p", 1, "m1")
	want := Expectation{CPUUsec: 5_000_000, PeakBytes: 500, Measured: true}

	ctx, cancel := context.WithCancel(t.Context())
	holder := start(ctx, b, request("a", p, 1))
	holder.next(t)
	holder.next(t)
	queued := start(t.Context(), b, expectRequest(p, KindNodeCheck, argv))
	if e := queued.next(t); e.Position != 1 {
		t.Fatalf("queued event = %+v, want position 1", e)
	}
	b.mu.Lock()
	waiting := b.waitingViewsLocked()
	b.mu.Unlock()
	if len(waiting) != 1 || waiting[0].Expected != want {
		t.Fatalf("waiting = %+v, want one request expected at %+v", waiting, want)
	}
	cancel()
	if err := holder.finish(t); !errors.Is(err, context.Canceled) {
		t.Fatalf("holder Acquire = %v, want context.Canceled", err)
	}
	grant := queued.next(t).Grant
	if grant == nil || grant.Expected != want {
		t.Fatalf("grant = %+v, want expectation %+v", grant, want)
	}
	if len(calls) != 1 {
		t.Fatalf("Expect was called %d times, want once, as the request queued", len(calls))
	}
}

// TestExpectedCostMeasuredKilledRunsLeftOut checks that a run killed at its memory cap or its time limit is left out of
// an expectation, so the request is expected at the latest run that was not killed.
func TestExpectedCostMeasuredKilledRunsLeftOut(t *testing.T) {
	s := openStore(t)
	argv := []string{"go", "test", "./..."}
	expectRun(t, s, KindCapture, argv, store.GateCost{CPUUsec: 2_000_000, PeakBytes: 20}, false, 100)
	expectRun(t, s, KindCapture, argv, store.GateCost{CPUUsec: 9_000_000, PeakBytes: 900}, true, 200)
	var calls []expectCall
	b := newExpectingBroker(t, s, expectFromStore(s, &calls), io.Discard)
	p := awakePool(t, "p", 1, "m1")

	grant := expectGranted(t, b, expectRequest(p, KindCapture, argv))
	if want := (Expectation{CPUUsec: 2_000_000, PeakBytes: 20, Measured: true}); grant.Expected != want {
		t.Fatalf("grant expected %+v, want %+v", grant.Expected, want)
	}
}

// TestExpectedCostMeasuredArgvNeverRunUnmeasured checks that a capture whose argv never ran queues unmeasured, though
// captures and node checks of other argvs ran, so no run of another command sets its expectation.
func TestExpectedCostMeasuredArgvNeverRunUnmeasured(t *testing.T) {
	s := openStore(t)
	capture := store.GateCost{CPUUsec: 7_000_000, PeakBytes: 70}
	nodeCheck := store.GateCost{CPUUsec: 3_000_000, PeakBytes: 30}
	expectRun(t, s, KindCapture, []string{"make", "check"}, capture, false, 300)
	expectRun(t, s, KindNodeCheck, []string{"make", "lint"}, nodeCheck, false, 400)
	var calls []expectCall
	b := newExpectingBroker(t, s, expectFromStore(s, &calls), io.Discard)
	p := awakePool(t, "p", 1, "m1")

	grant := expectGranted(t, b, expectRequest(p, KindCapture, []string{"make", "vet"}))
	if grant.Expected != (Expectation{}) {
		t.Fatalf("grant expected %+v, want unmeasured: no run of make vet", grant.Expected)
	}
}

// TestExpectedCostMeasuredNoKindUnmeasured checks that a request with no kind is unmeasured and is not expected at all,
// even when its command has run before.
func TestExpectedCostMeasuredNoKindUnmeasured(t *testing.T) {
	s := openStore(t)
	argv := []string{"make", "check"}
	expectRun(t, s, KindNodeCheck, argv, store.GateCost{CPUUsec: 1_000_000, PeakBytes: 10}, false, 100)
	var calls []expectCall
	b := newExpectingBroker(t, s, expectFromStore(s, &calls), io.Discard)
	p := awakePool(t, "p", 1, "m1")

	grant := expectGranted(t, b, expectRequest(p, "", argv))
	if len(calls) != 0 || grant.Expected.Measured {
		t.Fatalf("Expect calls = %+v, grant expected %+v; want no call and an unmeasured grant", calls, grant.Expected)
	}
}

// TestExpectedCostMeasuredFailedExpectQueuesUnmeasuredAndLogs checks that a request whose expectation cannot be read
// still queues and is granted, unmeasured, and that the error is logged.
func TestExpectedCostMeasuredFailedExpectQueuesUnmeasuredAndLogs(t *testing.T) {
	s := openStore(t)
	unreadable := func(context.Context, string, string, string, Kind, []string) (Expectation, error) {
		return Expectation{PeakBytes: 1, CPUUsec: 1, Measured: true}, errors.New("ledger unreadable")
	}
	var logs lockedLog
	b := newExpectingBroker(t, s, unreadable, &logs)
	p := awakePool(t, "p", 1, "m1")

	grant := expectGranted(t, b, expectRequest(p, KindCapture, []string{"go", "vet"}))
	if grant.Expected.Measured {
		t.Fatalf("grant expected %+v, want unmeasured after the expectation failed", grant.Expected)
	}
	out := logs.String()
	if !strings.Contains(out, "expected cost unread") || !strings.Contains(out, "ledger unreadable") {
		t.Fatalf("log = %q, want the expectation's error logged", out)
	}
}

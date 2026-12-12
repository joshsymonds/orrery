package grants

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"
)

// stallPointFunc is the type of a broker's StallPoint.
type stallPointFunc = func(
	ctx context.Context, project string, argv []string, workspace string,
) (time.Duration, int, error)

// stallPointCall is one call a broker makes to its StallPoint: the project, argv and workspace it asks about.
type stallPointCall struct {
	project   string
	argv      []string
	workspace string
}

// stallPointWant is the stall point the fake StallPoint answers, over stallRunsWant runs.
const (
	stallPointWant = 7 * time.Second
	stallRunsWant  = 4
)

// stallPointFrom returns a StallPoint that answers stallPointWant over stallRunsWant runs, and err, and appends each
// call it receives to calls.
func stallPointFrom(calls *[]stallPointCall, err error) stallPointFunc {
	return func(_ context.Context, project string, argv []string, workspace string) (time.Duration, int, error) {
		*calls = append(*calls, stallPointCall{project: project, argv: argv, workspace: workspace})
		return stallPointWant, stallRunsWant, err
	}
}

// stallSize is the measured size every command of the stall point tests is expected at.
func stallSize() Expectation {
	return Expectation{CPUUsec: 2_000_000, PeakBytes: 200, Measured: true}
}

// stallSizeExpect is an Expect that expects stallSize of every command.
func stallSizeExpect(context.Context, string, string, string, Kind, []string) (Expectation, error) {
	return stallSize(), nil
}

// newStallPointBroker returns a broker over a new store whose Expect is expect, whose StallPoint is stall, and whose
// warnings go to logs, closed when the test ends.
func newStallPointBroker(t *testing.T, expect expectFunc, stall stallPointFunc, logs io.Writer) *Broker {
	t.Helper()
	b := NewBroker(Config{
		Host: testHost, Store: openStore(t), Environ: commandEnv(), Now: fixedNow, Expect: expect, StallPoint: stall,
		Logger: slog.New(slog.NewTextHandler(logs, nil)),
	})
	t.Cleanup(b.Close)
	return b
}

// TestStallPointQueuedRequestCarriesPoint checks that a request reads its command's stall point as it queues, and that
// its waiting view and its grant carry the point and the count StallPoint gave, with the size Expect gave.
func TestStallPointQueuedRequestCarriesPoint(t *testing.T) {
	t.Parallel()
	var stalls []stallPointCall
	b := newStallPointBroker(t, stallSizeExpect, stallPointFrom(&stalls, nil), io.Discard)
	p := awakePool(t, "p", 1, "m1")
	want := Expectation{
		CPUUsec: 2_000_000, PeakBytes: 200, Measured: true, StallPointUsec: 7_000_000, StallPointRuns: 4,
	}
	argv := []string{"go", "test", "./..."}

	ctx, cancel := context.WithCancel(t.Context())
	holder := start(ctx, b, request("a", p, 1))
	holder.next(t)
	holder.next(t)
	req := expectRequest(p, KindCapture, argv)
	req.Workspace = "/work/orrery"
	queued := start(t.Context(), b, req)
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
	if len(stalls) != 1 || stalls[0].project != expectProject || !slices.Equal(stalls[0].argv, argv) ||
		stalls[0].workspace != "/work/orrery" {
		t.Fatalf("StallPoint calls = %+v, want one call for project %s, argv %v, workspace /work/orrery",
			stalls, expectProject, argv)
	}
}

// TestStallPointFailedReadLeavesSizeAndNoPoint checks that a request whose stall point cannot be read is granted at its
// size with no point, even though the read returned one with its error, and that the error is logged as a warning with
// the request.
func TestStallPointFailedReadLeavesSizeAndNoPoint(t *testing.T) {
	t.Parallel()
	var stalls []stallPointCall
	var logs lockedLog
	unreadable := stallPointFrom(&stalls, errors.New("stall ledger unreadable"))
	b := newStallPointBroker(t, stallSizeExpect, unreadable, &logs)
	p := awakePool(t, "p", 1, "m1")

	grant := expectGranted(t, b, expectRequest(p, KindCapture, []string{"go", "vet"}))
	if grant.Expected != stallSize() {
		t.Fatalf("grant expected %+v, want the size %+v with no stall point", grant.Expected, stallSize())
	}
	if len(stalls) != 1 {
		t.Fatalf("StallPoint was called %d times, want once", len(stalls))
	}
	out := logs.String()
	if !strings.Contains(out, "level=WARN") || !strings.Contains(out, "stall point unread") ||
		!strings.Contains(out, "stall ledger unreadable") || !strings.Contains(out, "project="+expectProject) {
		t.Fatalf("log = %q, want a warning with the stall point's error and the request's project", out)
	}
}

// TestStallPointNoKindIsNotRead checks that a request with no kind is not read a stall point, and is granted with no
// expectation at all.
func TestStallPointNoKindIsNotRead(t *testing.T) {
	t.Parallel()
	var stalls []stallPointCall
	b := newStallPointBroker(t, stallSizeExpect, stallPointFrom(&stalls, nil), io.Discard)
	p := awakePool(t, "p", 1, "m1")

	grant := expectGranted(t, b, expectRequest(p, "", []string{"make", "check"}))
	if len(stalls) != 0 || grant.Expected != (Expectation{}) {
		t.Fatalf("StallPoint calls = %+v, grant expected %+v; want no call and no expectation", stalls, grant.Expected)
	}
}

// TestStallPointKeptWhenRequestIsSizedByItsStart checks that a request sized by its starting requirement, because its
// command has no measured run, keeps the stall point its command has, with the size its starting requirement declares.
func TestStallPointKeptWhenRequestIsSizedByItsStart(t *testing.T) {
	t.Parallel()
	var stalls []stallPointCall
	unmeasured := func(context.Context, string, string, string, Kind, []string) (Expectation, error) {
		return Expectation{}, nil
	}
	b := newStallPointBroker(t, unmeasured, stallPointFrom(&stalls, nil), io.Discard)
	p := awakePool(t, "p", 1, "m1")

	req := expectRequest(p, KindCapture, []string{"go", "vet"})
	req.Starting = Requirement{Cores: 2, MemBytes: 300}
	grant := expectGranted(t, b, req)
	want := Expectation{
		PeakBytes: 300, CPUUsec: 2_000_000, WorkUsec: 1_000_000, Measured: true,
		StallPointUsec: 7_000_000, StallPointRuns: 4,
	}
	if grant.Expected != want {
		t.Fatalf("grant expected %+v, want %+v", grant.Expected, want)
	}
}

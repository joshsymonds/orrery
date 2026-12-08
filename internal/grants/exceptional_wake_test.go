package grants

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// normalAnswer is what fakeNormal answers for a machine: the median run time and the number of runs it is read from.
type normalAnswer struct {
	median time.Duration
	runs   int
}

// fakeNormal returns a Config.Normal that answers each machine answers names, and fails for any other machine.
func fakeNormal(answers map[string]normalAnswer) func(context.Context, NormalQuery) (time.Duration, int, error) {
	return func(_ context.Context, q NormalQuery) (time.Duration, int, error) {
		answer, ok := answers[q.Machine]
		if !ok {
			return 0, 0, fmt.Errorf("no normal run time for machine %q", q.Machine)
		}
		return answer.median, answer.runs, nil
	}
}

// newWatchRig returns a rig whose broker watches its granted runs, reading each normal run time with normal. The clock
// and the wakes are the rig's, and its fleet pool has one awake member.
func newWatchRig(t *testing.T, normal func(context.Context, NormalQuery) (time.Duration, int, error)) *wardenRig {
	t.Helper()
	clock := newWardenClock()
	wake, wakes := wardenWakes()
	b := NewBroker(Config{
		Host: testHost, Store: openStore(t), Environ: commandEnv(), Now: clock.Now,
		Logger: slog.New(slog.DiscardHandler), AfterFunc: clock.AfterFunc, Wake: wake, Normal: normal,
	})
	t.Cleanup(b.Close)
	return &wardenRig{b: b, clock: clock, wakes: wakes, fleet: awakePool(t, "fleet", 1, "m1")}
}

// watchedRequest is a capture for the rig's fleet, whose run is given limit as its time limit and has the labels of an
// epic's task.
func watchedRequest(r *wardenRig, limit time.Duration) Request {
	req := captureRequest(r.fleet, "a")
	req.Limit = limit
	req.Epic, req.Ref, req.Task = "E1", "cap1", "T3"
	return req
}

// watchedGrant is a granted run a test watches: its grant id, the call that holds it, and the cancel that ends the call.
type watchedGrant struct {
	id   string
	hold *call
	end  context.CancelFunc
}

// grantWatched starts req on the rig's broker and waits for its grant. The warden is woken once for the request's wait,
// and the run's normal run time is read before grantWatched returns, so the run is judged from its grant on.
func grantWatched(t *testing.T, r *wardenRig, req Request) watchedGrant {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	c := start(ctx, r.b, req)
	if e := c.next(t); e.Position != 1 {
		t.Fatalf("event = %+v, want position 1", e)
	}
	wantReasons(t, r.nextWake(t), WakeNothingRuns)
	grant := c.next(t).Grant
	if grant == nil {
		t.Fatal("run got no grant")
	}
	r.flush()
	return watchedGrant{id: grant.ID, hold: c, end: cancel}
}

// boardRunOf returns the run of grant id on the rig's host board.
func boardRunOf(t *testing.T, b *Broker, id string) BoardRun {
	t.Helper()
	for _, run := range b.Board(testHost).Running {
		if run.Grant == id {
			return run
		}
	}
	t.Fatalf("grant %s is not on the board", id)
	return BoardRun{}
}

// wantWhyHas fails the test unless the Why line of w contains each of parts.
func wantWhyHas(t *testing.T, w WardenWake, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(w.Why[0], part) {
			t.Fatalf("Why = %q, want it to contain %q", w.Why[0], part)
		}
	}
}

// TestExceptionalRunWakesPoints checks the two points ExceptionalPoints gives a run whose normal time is normal.
func TestExceptionalRunWakesPoints(t *testing.T) {
	cases := []struct {
		name                      string
		normal, failure, disaster time.Duration
	}{
		{"one minute", time.Minute, 5 * time.Minute, 6 * time.Minute},
		{"five minutes", 5 * time.Minute, 10 * time.Minute, 30 * time.Minute},
		{"twenty seconds", 20 * time.Second, 4*time.Minute + 20*time.Second, 4*time.Minute + 20*time.Second},
		{"ten minutes", 10 * time.Minute, 20 * time.Minute, 35 * time.Minute},
		{"three hours", 3 * time.Hour, 6 * time.Hour, 6 * time.Hour},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			failure, disaster := ExceptionalPoints(tc.normal)
			if failure != tc.failure || disaster != tc.disaster {
				t.Fatalf("ExceptionalPoints(%v) = %v, %v; want %v, %v",
					tc.normal, failure, disaster, tc.failure, tc.disaster)
			}
		})
	}
}

// TestExceptionalRunWakesFiveMinuteNormalAtTenAndDisasterAtThirty checks a run whose normal is five minutes: nothing wakes
// the warden at 9m59s, the failure point at 10m marks the run and wakes the warden, and the disaster point at 30m marks it
// and wakes the warden again.
func TestExceptionalRunWakesFiveMinuteNormalAtTenAndDisasterAtThirty(t *testing.T) {
	r := newWatchRig(t, fakeNormal(map[string]normalAnswer{testHost: {5 * time.Minute, 5}}))
	watched := grantWatched(t, r, watchedRequest(r, 0))
	if n := r.clock.pending(); n != 1 {
		t.Fatalf("%d timers pending, want the one exceptional-run timer", n)
	}
	r.clock.advance(9*time.Minute + 59*time.Second)
	r.noWake(t)

	r.clock.advance(time.Second)
	failure := r.nextWake(t)
	wantReasons(t, failure, WakeExceptional)
	wantWhyHas(t, failure, "grant "+watched.id, "ref cap1", "kind capture", "epic E1", "task T3",
		"running 10m0s", "normal 5m0s from 5 runs on "+testHost, "marked failure, past its failure point at 10m0s")
	if run := boardRunOf(t, r.b, watched.id); run.Mark != MarkFailure || run.Point != 10*time.Minute ||
		run.Disaster != 30*time.Minute || run.Normal != 5*time.Minute || run.NormalRuns != 5 {
		t.Fatalf("board run = %+v, want marked failure with points 10m and 30m on a 5m normal from 5 runs", run)
	}

	r.clock.advance(19*time.Minute + 59*time.Second)
	r.noWake(t)
	r.clock.advance(time.Second)
	disaster := r.nextWake(t)
	wantReasons(t, disaster, WakeExceptional)
	wantWhyHas(t, disaster, "marked disaster, past its disaster point at 30m0s")
	if run := boardRunOf(t, r.b, watched.id); run.Mark != MarkDisaster {
		t.Fatalf("board run marked %q, want %q", run.Mark, MarkDisaster)
	}
}

// TestExceptionalRunWakesNotTwentySecondNormalAtFiftySeconds checks a run whose normal is twenty seconds, which has its
// failure point at 4m20s and not at the 40s that twice its normal would give: no wake at 50s or at 4m19s. Its two points
// coincide at 4m20s, so the run is marked failure and then disaster, with a wake for each, and the two wakes may arrive
// either way round.
func TestExceptionalRunWakesNotTwentySecondNormalAtFiftySeconds(t *testing.T) {
	r := newWatchRig(t, fakeNormal(map[string]normalAnswer{testHost: {20 * time.Second, 5}}))
	grantWatched(t, r, watchedRequest(r, 0))
	r.clock.advance(50 * time.Second)
	r.noWake(t)
	r.clock.advance(4*time.Minute + 19*time.Second - 50*time.Second)
	r.noWake(t)
	r.clock.advance(time.Second)
	first, second := r.nextWake(t), r.nextWake(t)
	wantReasons(t, first, WakeExceptional)
	wantReasons(t, second, WakeExceptional)
	if strings.Contains(first.Why[0], "marked disaster") {
		first, second = second, first
	}
	wantWhyHas(t, first, "normal 20s from 5 runs on "+testHost, "marked failure, past its failure point at 4m20s")
	wantWhyHas(t, second, "marked disaster, past its disaster point at 4m20s")
	r.noWake(t)
}

// TestExceptionalRunWakesNoneInsideItsPoint checks that nothing wakes the warden for a run inside its point, and for a run
// with no point at all: one with no limit and fewer than five runs, or one whose normal run time cannot be read. Such a run
// is never marked, and no timer is armed for it.
func TestExceptionalRunWakesNoneInsideItsPoint(t *testing.T) {
	t.Run("inside the failure point", func(t *testing.T) {
		r := newWatchRig(t, fakeNormal(map[string]normalAnswer{testHost: {5 * time.Minute, 5}}))
		grantWatched(t, r, watchedRequest(r, 0))
		r.clock.advance(9*time.Minute + 59*time.Second)
		r.noWake(t)
	})
	t.Run("no limit and fewer than five runs", func(t *testing.T) {
		r := newWatchRig(t, fakeNormal(map[string]normalAnswer{testHost: {time.Minute, 2}}))
		watched := grantWatched(t, r, watchedRequest(r, 0))
		if n := r.clock.pending(); n != 0 {
			t.Fatalf("%d timers pending for a run with no point, want none", n)
		}
		r.clock.advance(time.Hour)
		r.noWake(t)
		if run := boardRunOf(t, r.b, watched.id); run.Mark != "" || run.Point != 0 {
			t.Fatalf("board run = %+v, want no mark and no point", run)
		}
	})
	t.Run("normal unread", func(t *testing.T) {
		r := newWatchRig(t, fakeNormal(nil))
		grantWatched(t, r, watchedRequest(r, time.Hour))
		r.clock.advance(time.Hour)
		r.noWake(t)
	})
}

// TestExceptionalRunWakesHalfLimitWithFewerThanFiveRuns checks a run whose history has fewer than five runs: its normal is
// half its limit, whatever the history's median, so a limit of twenty minutes gives a ten minute normal and a failure point
// at twenty minutes.
func TestExceptionalRunWakesHalfLimitWithFewerThanFiveRuns(t *testing.T) {
	r := newWatchRig(t, fakeNormal(map[string]normalAnswer{testHost: {time.Hour, 4}}))
	watched := grantWatched(t, r, watchedRequest(r, 20*time.Minute))
	r.clock.advance(19*time.Minute + 59*time.Second)
	r.noWake(t)
	r.clock.advance(time.Second)
	w := r.nextWake(t)
	wantReasons(t, w, WakeExceptional)
	wantWhyHas(t, w, "normal 10m0s, half its limit, on "+testHost, "marked failure, past its failure point at 20m0s")
	if run := boardRunOf(t, r.b, watched.id); run.Normal != 10*time.Minute || run.NormalRuns != 4 {
		t.Fatalf("board run = %+v, want a 10m normal from 4 runs", run)
	}
}

// TestExceptionalRunWakesReportedMachineHistory checks that a run is judged against the normal run time Config.Normal
// gives for the machine it reports. On the request's host its normal is a minute, so its failure point is at five minutes;
// once it reports the slow machine, whose normal is ten minutes, the failure point moves to twenty, and nothing wakes the
// warden at five minutes or at 19m59s.
func TestExceptionalRunWakesReportedMachineHistory(t *testing.T) {
	r := newWatchRig(t, fakeNormal(map[string]normalAnswer{
		testHost: {time.Minute, 5},
		"slow":   {10 * time.Minute, 5},
	}))
	watched := grantWatched(t, r, watchedRequest(r, 0))
	r.clock.advance(time.Minute)
	r.b.ReportMachine(watched.id, "slow")
	r.flush()
	if run := boardRunOf(t, r.b, watched.id); run.Machine != "slow" || run.Normal != 10*time.Minute ||
		run.Point != 20*time.Minute {
		t.Fatalf("board run = %+v, want machine slow, a 10m normal and a point at 20m", run)
	}
	r.clock.advance(18*time.Minute + 59*time.Second)
	r.noWake(t)
	r.clock.advance(time.Second)
	w := r.nextWake(t)
	wantReasons(t, w, WakeExceptional)
	wantWhyHas(t, w, "normal 10m0s from 5 runs on slow", "marked failure, past its failure point at 20m0s")
}

// TestExceptionalRunWakesLookAgain checks LookAgain: it wakes the warden for the run after the delay whatever the run's
// mark, and it returns ErrNotRunning for a grant that is not running.
func TestExceptionalRunWakesLookAgain(t *testing.T) {
	r := newWatchRig(t, fakeNormal(map[string]normalAnswer{testHost: {5 * time.Minute, 5}}))
	watched := grantWatched(t, r, watchedRequest(r, 0))
	if err := r.b.LookAgain(watched.id, 3*time.Minute); err != nil {
		t.Fatalf("LookAgain: %v", err)
	}
	r.clock.advance(2*time.Minute + 59*time.Second)
	r.noWake(t)
	r.clock.advance(time.Second)
	look := r.nextWake(t)
	wantReasons(t, look, WakeExceptional)
	wantWhyHas(t, look, "not marked")

	r.clock.advance(7 * time.Minute)
	failure := r.nextWake(t)
	wantReasons(t, failure, WakeExceptional)
	wantWhyHas(t, failure, "marked failure, past its failure point at 10m0s")

	if err := r.b.LookAgain(watched.id, time.Minute); err != nil {
		t.Fatalf("LookAgain of a marked run: %v", err)
	}
	r.clock.advance(time.Minute)
	again := r.nextWake(t)
	wantReasons(t, again, WakeExceptional)
	wantWhyHas(t, again, "marked failure, past its failure point at 10m0s")

	watched.end()
	if err := watched.hold.finish(t); !errors.Is(err, context.Canceled) {
		t.Fatalf("holder Acquire = %v, want context.Canceled", err)
	}
	if err := r.b.LookAgain(watched.id, time.Minute); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("LookAgain of a grant that ended = %v, want ErrNotRunning", err)
	}
	if err := r.b.LookAgain("no-such-grant", time.Minute); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("LookAgain of an unknown grant = %v, want ErrNotRunning", err)
	}
}

package grants

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

// stallAt returns the report of a run that has stalled for stall, past a stall point of 9s that is read from the newest 10
// passing runs of its command.
func stallAt(stall time.Duration) StallReport {
	return StallReport{Stall: stall, Point: 9 * time.Second, PointRuns: 10}
}

// reportStall makes the stall report of grant on b, and fails the test if b refuses it.
func reportStall(t *testing.T, b *Broker, grant string, report StallReport) {
	t.Helper()
	if err := b.ReportStall(grant, report); err != nil {
		t.Fatalf("ReportStall(%s, %+v): %v", grant, report, err)
	}
}

// wantWokenRuns fails the test unless w is a wake for exactly runs, in order.
func wantWokenRuns(t *testing.T, w WardenWake, runs ...WokenRun) {
	t.Helper()
	if !reflect.DeepEqual(w.Runs, runs) {
		t.Fatalf("wake Runs = %+v, want %+v", w.Runs, runs)
	}
}

// TestStallWakeBrokerOneWakeOnStall checks a stall report on a granted run: the run bears the stall mark on its board, and
// the warden is woken once, for that run, with the stall, the stall point and the count in its Why and in its Runs.
func TestStallWakeBrokerOneWakeOnStall(t *testing.T) {
	r := newWatchRig(t, fakeNormal(map[string]normalAnswer{testHost: {5 * time.Minute, 5}}))
	watched := grantWatched(t, r, watchedRequest(r, 0))
	reportStall(t, r.b, watched.id, stallAt(12*time.Second))
	w := r.nextWake(t)
	wantReasons(t, w, WakeExceptional)
	wantWhyHas(t, w, "grant "+watched.id, "ref cap1",
		"stalled 12s, past its stall point 9s, the longest stall of its newest 10 passing runs")
	wantWokenRuns(t, w, WokenRun{
		Grant: watched.id, For: WakeForStall, Stall: 12 * time.Second, StallPoint: 9 * time.Second, StallPointRuns: 10,
	})
	if run := boardRunOf(t, r.b, watched.id); !run.Stalled || run.Stall != 12*time.Second || run.Mark != "" {
		t.Fatalf("board run = %+v, want stalled for 12s and no mark", run)
	}
	r.noWake(t)
}

// TestStallWakeBrokerSecondReportWakesNothing checks that a report for a run that already bears the stall mark wakes
// nothing, though it sets the stall last reported. An Ended report lifts only the stall mark, and wakes nothing, whether
// or not the run bore it.
func TestStallWakeBrokerSecondReportWakesNothing(t *testing.T) {
	r := newWatchRig(t, fakeNormal(map[string]normalAnswer{testHost: {5 * time.Minute, 5}}))
	watched := grantWatched(t, r, watchedRequest(r, 0))
	reportStall(t, r.b, watched.id, stallAt(12*time.Second))
	r.nextWake(t)
	reportStall(t, r.b, watched.id, stallAt(15*time.Second))
	r.noWake(t)
	if run := boardRunOf(t, r.b, watched.id); !run.Stalled || run.Stall != 15*time.Second {
		t.Fatalf("board run = %+v, want stalled for the 15s last reported", run)
	}
	reportStall(t, r.b, watched.id, StallReport{Ended: true})
	r.noWake(t)
	if run := boardRunOf(t, r.b, watched.id); run.Stalled || run.Mark != "" {
		t.Fatalf("board run = %+v, want the stall mark lifted and no mark", run)
	}
	reportStall(t, r.b, watched.id, StallReport{Ended: true})
	r.noWake(t)
}

// TestStallWakeBrokerLaterStallAsksWhenItOutlastsIt checks that a stall after one that has ended asks the ruling only when
// it outlasts every stall the run has reported before: 11s after a stall of 12s marks the run and wakes nothing, and 13s
// wakes the warden for it.
func TestStallWakeBrokerLaterStallAsksWhenItOutlastsIt(t *testing.T) {
	r := newWatchRig(t, fakeNormal(map[string]normalAnswer{testHost: {5 * time.Minute, 5}}))
	watched := grantWatched(t, r, watchedRequest(r, 0))
	reportStall(t, r.b, watched.id, stallAt(12*time.Second))
	r.nextWake(t)
	reportStall(t, r.b, watched.id, StallReport{Ended: true})
	reportStall(t, r.b, watched.id, stallAt(11*time.Second))
	r.noWake(t)
	if run := boardRunOf(t, r.b, watched.id); !run.Stalled || run.Stall != 11*time.Second {
		t.Fatalf("board run = %+v, want stalled for 11s", run)
	}
	reportStall(t, r.b, watched.id, StallReport{Ended: true})
	reportStall(t, r.b, watched.id, stallAt(13*time.Second))
	w := r.nextWake(t)
	wantReasons(t, w, WakeExceptional)
	wantWokenRuns(t, w, WokenRun{
		Grant: watched.id, For: WakeForStall, Stall: 13 * time.Second, StallPoint: 9 * time.Second, StallPointRuns: 10,
	})
}

// TestStallWakeBrokerStalledRunWokenAtFailureAndKeepsItsMark checks a stalled run that then passes its failure point: it is
// woken for the stall, and again at the failure point, and it is still marked failure once progress lifts the stall mark.
func TestStallWakeBrokerStalledRunWokenAtFailureAndKeepsItsMark(t *testing.T) {
	r := newWatchRig(t, fakeNormal(map[string]normalAnswer{testHost: {5 * time.Minute, 5}}))
	watched := grantWatched(t, r, watchedRequest(r, 0))
	reportStall(t, r.b, watched.id, stallAt(12*time.Second))
	stall := r.nextWake(t)
	wantReasons(t, stall, WakeExceptional)
	wantWokenRuns(t, stall, WokenRun{
		Grant: watched.id, For: WakeForStall, Stall: 12 * time.Second, StallPoint: 9 * time.Second, StallPointRuns: 10,
	})
	r.clock.advance(9*time.Minute + 59*time.Second)
	r.noWake(t)
	r.clock.advance(time.Second)
	failure := r.nextWake(t)
	wantReasons(t, failure, WakeExceptional)
	wantWhyHas(t, failure, "marked failure, past its failure point at 10m0s")
	wantWokenRuns(t, failure, WokenRun{Grant: watched.id, For: WakeForFailure})
	if run := boardRunOf(t, r.b, watched.id); run.Mark != MarkFailure || !run.Stalled {
		t.Fatalf("board run = %+v, want marked failure and stalled", run)
	}
	reportStall(t, r.b, watched.id, StallReport{Ended: true})
	r.noWake(t)
	if run := boardRunOf(t, r.b, watched.id); run.Mark != MarkFailure || run.Stalled {
		t.Fatalf("board run = %+v, want still marked failure and no longer stalled", run)
	}
}

// TestStallWakeBrokerNoStallPointWakesAtItsPoints checks a run with no stall point: nothing wakes the warden for it but its
// failure point and its disaster point, each at the offset ExceptionalPoints gives, and each wake names the run.
func TestStallWakeBrokerNoStallPointWakesAtItsPoints(t *testing.T) {
	r := newWatchRig(t, fakeNormal(map[string]normalAnswer{testHost: {5 * time.Minute, 5}}))
	watched := grantWatched(t, r, watchedRequest(r, 0))
	failure, disaster := ExceptionalPoints(5 * time.Minute)
	r.clock.advance(failure - time.Second)
	r.noWake(t)
	r.clock.advance(time.Second)
	atFailure := r.nextWake(t)
	wantReasons(t, atFailure, WakeExceptional)
	wantWokenRuns(t, atFailure, WokenRun{Grant: watched.id, For: WakeForFailure})
	r.clock.advance(disaster - failure - time.Second)
	r.noWake(t)
	r.clock.advance(time.Second)
	atDisaster := r.nextWake(t)
	wantReasons(t, atDisaster, WakeExceptional)
	wantWokenRuns(t, atDisaster, WokenRun{Grant: watched.id, For: WakeForDisaster})
	r.noWake(t)
	if run := boardRunOf(t, r.b, watched.id); run.Stalled || run.Mark != MarkDisaster {
		t.Fatalf("board run = %+v, want marked disaster and not stalled", run)
	}
}

// TestStallWakeBrokerLookWakeNamesTheLook checks a due look: it wakes the warden for the run, with the look and the time it
// was asked for in Runs, and it does so too while the run bears the stall mark.
func TestStallWakeBrokerLookWakeNamesTheLook(t *testing.T) {
	r := newWatchRig(t, fakeNormal(map[string]normalAnswer{testHost: {5 * time.Minute, 5}}))
	watched := grantWatched(t, r, watchedRequest(r, 0))
	lookAt := r.clock.Now().Add(3 * time.Minute)
	if err := r.b.LookAgain(watched.id, 3*time.Minute); err != nil {
		t.Fatalf("LookAgain: %v", err)
	}
	r.clock.advance(3 * time.Minute)
	look := r.nextWake(t)
	wantReasons(t, look, WakeExceptional)
	wantWokenRuns(t, look, WokenRun{Grant: watched.id, For: WakeForLook, LookAt: lookAt})
	r.noWake(t)

	reportStall(t, r.b, watched.id, stallAt(12*time.Second))
	stall := r.nextWake(t)
	wantWokenRuns(t, stall, WokenRun{
		Grant: watched.id, For: WakeForStall, Stall: 12 * time.Second, StallPoint: 9 * time.Second, StallPointRuns: 10,
	})
	if err := r.b.LookAgain(watched.id, time.Minute); err != nil {
		t.Fatalf("LookAgain of a stalled run: %v", err)
	}
	lookAt = r.clock.Now().Add(time.Minute)
	r.clock.advance(time.Minute)
	again := r.nextWake(t)
	wantReasons(t, again, WakeExceptional)
	wantWokenRuns(t, again, WokenRun{Grant: watched.id, For: WakeForLook, LookAt: lookAt})
}

// TestStallWakeBrokerNotGrantedGivesNotRunning checks a stall report for a grant that is not a granted run: one that was
// never granted, and one whose run has ended, each give ErrNotRunning.
func TestStallWakeBrokerNotGrantedGivesNotRunning(t *testing.T) {
	r := newWatchRig(t, fakeNormal(map[string]normalAnswer{testHost: {5 * time.Minute, 5}}))
	watched := grantWatched(t, r, watchedRequest(r, 0))
	if err := r.b.ReportStall("no-such-grant", stallAt(12*time.Second)); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("ReportStall of an unknown grant = %v, want ErrNotRunning", err)
	}
	watched.end()
	if err := watched.hold.finish(t); !errors.Is(err, context.Canceled) {
		t.Fatalf("holder Acquire = %v, want context.Canceled", err)
	}
	if err := r.b.ReportStall(watched.id, stallAt(12*time.Second)); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("ReportStall of a grant that ended = %v, want ErrNotRunning", err)
	}
}

// A fresh episode during fleet recovery need not beat an earlier record.
func TestFleetR6_FreshStallDuringLook(t *testing.T) {
	rig := newWatchRig(t, fakeNormal(map[string]normalAnswer{testHost: {5 * time.Minute, 5}}))
	watched := grantWatched(t, rig, watchedRequest(rig, 0))
	rig.b.mu.Lock()
	rig.b.rulings = &RulingConfig{}
	rig.b.mu.Unlock()
	reportStall(t, rig.b, watched.id, stallAt(30*time.Second))
	rig.nextWake(t)
	if err := rig.b.LookAgain(watched.id, 2*time.Minute); err != nil {
		t.Fatal(err)
	}
	reportStall(t, rig.b, watched.id, StallReport{Ended: true})
	reportStall(t, rig.b, watched.id, stallAt(12*time.Second))
	wantWokenRuns(
		t,
		rig.nextWake(t),
		WokenRun{
			Grant:          watched.id,
			For:            WakeForStall,
			Stall:          12 * time.Second,
			StallPoint:     9 * time.Second,
			StallPointRuns: 10,
		},
	)
}

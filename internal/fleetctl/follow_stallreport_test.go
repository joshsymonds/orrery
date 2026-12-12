package fleetctl_test

import (
	"io"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	"github.com/joshsymonds/orrery/internal/fleethost"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// followStallReport reports one stall of the gate of follow, as followHost sends it, and returns the answer. It fails the test when
// the report is refused.
func followStallReport(
	t *testing.T, keeper *fleetctl.Keeper, follow string, report *fleetv1.StallReport,
) *fleetv1.ReportResponse {
	t.Helper()
	req := &fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_Output{Output: &fleetv1.Output{
		Follow: follow, Stall: report,
	}}}
	resp, err := keeper.Report(t.Context(), followHost, req)
	if err != nil {
		t.Fatalf("Report stall of follow %s: %v", follow, err)
	}
	return resp
}

// stallFeedOf returns the feed of follow as the stall of its gate is read from it. It fails the test when the feed reports none.
func stallFeedOf(t *testing.T, feed fleethost.FollowFeed) fleethost.StallFeed {
	t.Helper()
	stalling, ok := feed.(fleethost.StallFeed)
	if !ok {
		t.Fatalf("feed %T reports no stall, want a StallFeed", feed)
	}
	return stalling
}

// requireOpen fails the test unless changed is open: a change in the stall has not been signaled yet.
func requireOpen(t *testing.T, changed <-chan struct{}) {
	t.Helper()
	select {
	case <-changed:
		t.Fatal("the change channel is closed, want it open until the stall changes")
	default:
	}
}

// requireClosed fails the test unless changed is closed: the stall has changed since changed was read.
func requireClosed(t *testing.T, changed <-chan struct{}) {
	t.Helper()
	select {
	case <-changed:
	default:
		t.Fatal("the change channel is open, want it closed by the change in the stall")
	}
}

// TestStallReportFeedPushedRecorded checks that a stall report pushed for a follow with a feed is read back through the feed, and
// that the change channel the feed returned closes at the report, as the next change in the stall.
func TestStallReportFeedPushedRecorded(t *testing.T) {
	t.Parallel()
	keeper, _, _ := testKeeper(t, io.Discard)
	follow := followItem(t, keeper)
	feed := stallFeedOf(t, keeper.Feed(followHost, follow, 0))

	stall, changed := feed.Stall()
	if stall != (hostexec.Stall{}) {
		t.Fatalf("stall before any report = %+v, want none", stall)
	}
	requireOpen(t, changed)

	first := &fleetv1.StallReport{StallUsec: 5_000_000, PointUsec: 3_000_000, PointRuns: 4}
	if resp := followStallReport(t, keeper, follow, first); resp.GetHold() || resp.GetNeed() != 0 {
		t.Fatalf("stall report answered hold %v need %d, want an empty answer", resp.GetHold(), resp.GetNeed())
	}
	requireClosed(t, changed)

	stall, changed = feed.Stall()
	want := hostexec.Stall{Stalled: true, Stall: 5 * time.Second, Point: 3 * time.Second, PointRuns: 4}
	if stall != want {
		t.Fatalf("stall after the report = %+v, want %+v", stall, want)
	}
	requireOpen(t, changed)
}

// TestStallReportFeedEndedNotStalled checks that a report whose stall progress ended reads as not stalled, and keeps the stall's
// length and stall point as the report gives them.
func TestStallReportFeedEndedNotStalled(t *testing.T) {
	t.Parallel()
	keeper, _, _ := testKeeper(t, io.Discard)
	follow := followItem(t, keeper)
	feed := stallFeedOf(t, keeper.Feed(followHost, follow, 0))

	followStallReport(t, keeper, follow, &fleetv1.StallReport{StallUsec: 2_000_000, PointUsec: 3_000_000, PointRuns: 4})
	followStallReport(t, keeper, follow, &fleetv1.StallReport{
		StallUsec: 2_500_000, PointUsec: 3_000_000, PointRuns: 4, Ended: true,
	})

	stall, _ := feed.Stall()
	want := hostexec.Stall{Stalled: false, Stall: 2500 * time.Millisecond, Point: 3 * time.Second, PointRuns: 4}
	if stall != want {
		t.Fatalf("stall after an ended report = %+v, want %+v", stall, want)
	}
}

// TestStallReportFeedNoFeedRegistered checks that a stall report pushed while no feed is registered for its follow is answered
// with an empty answer, and is still read by the feed registered after it.
func TestStallReportFeedNoFeedRegistered(t *testing.T) {
	t.Parallel()
	keeper, _, _ := testKeeper(t, io.Discard)
	follow := followItem(t, keeper)

	report := &fleetv1.StallReport{StallUsec: 7_000_000, PointUsec: 3_000_000, PointRuns: 2}
	if resp := followStallReport(t, keeper, follow, report); resp.GetHold() || resp.GetNeed() != 0 {
		t.Fatalf(
			"stall report with no feed answered hold %v need %d, want an empty answer",
			resp.GetHold(), resp.GetNeed(),
		)
	}

	feed := stallFeedOf(t, keeper.Feed(followHost, follow, 0))
	stall, _ := feed.Stall()
	want := hostexec.Stall{Stalled: true, Stall: 7 * time.Second, Point: 3 * time.Second, PointRuns: 2}
	if stall != want {
		t.Fatalf("stall of a feed registered after the report = %+v, want %+v", stall, want)
	}
}

// TestStallReportFeedDroppedOnSettle checks that the stall of a follow is dropped once the follow settles: the change channel read
// before the Result closes at the settle, and the stall reads as none afterwards.
func TestStallReportFeedDroppedOnSettle(t *testing.T) {
	t.Parallel()
	keeper, _, _ := testKeeper(t, io.Discard)
	follow := followItem(t, keeper)
	feed := stallFeedOf(t, keeper.Feed(followHost, follow, 0))

	followStallReport(t, keeper, follow, &fleetv1.StallReport{StallUsec: 5_000_000, PointUsec: 3_000_000, PointRuns: 4})
	_, changed := feed.Stall()
	requireOpen(t, changed)

	if _, err := keeper.Report(t.Context(), followHost, resultReport(follow)); err != nil {
		t.Fatalf("Report result of follow %s: %v", follow, err)
	}
	requireClosed(t, changed)
	if stall, next := feed.Stall(); stall != (hostexec.Stall{}) || next != nil {
		t.Fatalf("stall of a settled follow = %+v, channel %v, want none and no channel", stall, next)
	}
}

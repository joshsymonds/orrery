package gateway_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/accountroute"
	"github.com/joshsymonds/orrery/internal/gateway"
)

func TestUsageRetentionHeldRoute(t *testing.T) {
	t.Parallel()

	snap := failoverSnapshot()
	snap.Default = "work-1"
	routes := newReloadRoutes(snap)
	f := failoverFixture{
		t: t, readings: &failoverReadings{}, ledger: &recordingLedger{},
		clock:    &failoverClock{reloadClock: newReloadClock(), at: time.Unix(failoverNow, 0)},
		upstream: newFakeAnthropic(t, replyWith(t, http.StatusOK)),
	}
	gw, err := gateway.New(gateway.Config{
		Routes: routes, Ledger: f.ledger, Readings: f.readings, Clock: f.clock,
		Interval: reloadInterval, AnthropicUpstream: f.upstream.url(), Logger: discardLogger(),
	})
	if err != nil {
		t.Fatal(err)
	}
	f.gw = gw
	if err := gw.Load(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.run = startReload(t, gw, f.clock.reloadClock)
	defer f.run.stop()

	check := func(label, session, pin, resolved, target, reason string) {
		t.Helper()
		if f.serve(session, pin) != bearer(target) {
			t.Fatalf("%s: upstream did not receive the credential of %s", label, target)
		}
		f.requireRow(target, resolved, reason)
		row := f.lastStart()
		t.Logf("%s: dir=%q resolved=%s account=%s reason=%q",
			label, row.Directory, row.ResolvedAccount, row.Account, row.Reason)
		if session == failoverSessionW1 && pin == "" && row.PinnedBy != failoverDirWork1 {
			t.Fatalf("%s: lost directory pin: %q", label, row.PinnedBy)
		}
	}
	limit := failoverLimit("work-1", "5h", 600)
	reason := accountroute.FailoverReason(limit.Claim, *limit.Reset)
	two := failoverHeadroom("work-2", "5h", 0.21)
	three := failoverHeadroom("work-3", "5h", 0.0)
	three.Reset = nil
	f.reload(limit, two, three)
	check("unknown zero excluded", failoverSessionW1, "", "work-1", "work-2", reason)
	three.Reset = new(int64(failoverNow + 90))
	f.reload(limit, two, three)
	check("repaired peer ranks higher, default keeps held choice", "", "", "work-1", "work-2", reason)
	check("header overrides default", "", "work-1", "work-1", "work-1", "")
	check("unrelated directory pin", failoverSessionSol, "", "solo", "solo", "")

	two.Dropped = true
	f.reload(limit, two, three)
	check("held reading dropped", failoverSessionW1, "", "work-1", "work-3", reason)
	f.clock.at = time.Unix(*three.Reset, 0)
	check("held peer expires, no valid sibling", "", "", "work-1", "work-1", "")
	two.Dropped = false
	f.reload(limit, two, three)
	check("known reset repair", failoverSessionW1, "", "work-1", "work-2", reason)

	limit = failoverLimit("work-1", "5h", 900)
	three = failoverHeadroom("work-3", "5h", 0.0)
	f.reload(limit, two, three)
	check("superseding reset reranks", "", "", "work-1", "work-3", accountroute.FailoverReason("5h", *limit.Reset))
	limit.Claim = "7d"
	two.Claim, three.Claim = limit.Claim, limit.Claim
	three.Utilization = new(0.9)
	f.reload(limit, two, three)
	check("new claim at same reset", "", "", "work-1", "work-2", accountroute.FailoverReason("7d", *limit.Reset))
	limit.Dropped = true
	snap.Default = ""
	routes.set(snap, nil)
	f.reload(limit, two, three)
	check("invalidated source returns to pin", failoverSessionW1, "", "work-1", "work-1", "")
	if f.serve("", "") != callerAuthorization || f.lastStart().ResolvedAccount != "" || f.lastStart().Reason != "" {
		t.Fatal("unset default must leave caller login untouched")
	}
}

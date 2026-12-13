package fleetctl_test

import (
	"context"
	"strings"
	"testing"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

func TestCursorBackpressureSurvivesReconnect(t *testing.T) {
	t.Parallel()
	rig := newPaneRig(t)
	k := rig.keeper
	follow := followItem(t, k)
	put := func(i int64) {
		t.Helper()
		if err := k.Cursor(
			t.Context(),
			followHost,
			&fleetv1.Cursor{Follow: follow, Consumed: i, ReplayFrom: i},
		); err != nil {
			t.Fatal(err)
		}
	}
	put(1)
	first := takeWorks(t, k, followHost, 2)[1]
	for i := int64(2); i <= 100; i++ {
		put(i)
	}
	marker := queueUpdate(t, k, followHost, "new-build")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	k = rig.newKeeper()
	works, done := startTake(ctx, k, followHost)
	if w := (<-works); w.GetFollow() == nil {
		t.Fatalf("missing follow: %v", w)
	}
	if w := <-works; w.GetId() != marker {
		t.Fatalf("cursor overtook operations: %v", w)
	}
	if w := <-works; w.GetId() != first.GetId() {
		t.Fatalf("missing replay: %v", w)
	}
	second := queueUpdate(t, k, followHost, "next-build")
	if w := <-works; w.GetId() != second {
		t.Fatalf("second cursor before settlement: %v", w)
	}
	if _, err := k.Report(ctx, followHost, resultReport(first.GetId())); err != nil {
		t.Fatal(err)
	}
	if w := <-works; w.GetCursor().GetConsumed() != 100 {
		t.Fatalf("want latest cursor, got %v", w)
	}
	endTake(t, cancel, done)
}

func TestRecentHeartbeatDuringHostWait(t *testing.T) {
	t.Parallel()
	rig := newPaneRig(t)
	reportFrom(t, rig.keeper, heartbeatReport())
	end, works, done := startOpenTake(t, rig.keeper)
	defer endTake(t, end, done)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	answers := startCallHost(ctx, rig.keeper, commandWork())
	<-works
	cancel()
	err := (<-answers).err
	if err == nil || strings.Contains(err.Error(), "unavailable") || !strings.Contains(err.Error(), "unconfirmed") {
		t.Fatalf("healthy host, unanswered work: %v", err)
	}
}

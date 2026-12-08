package fleetctl_test

import (
	"bytes"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// gitWork returns the Work of a git host-work kind, without an id. A CallHost of it waits without a bound.
func gitWork() *fleetv1.Work {
	return &fleetv1.Work{Kind: &fleetv1.Work_Git{Git: &fleetv1.Git{}}}
}

// syncBuffer is a bytes.Buffer that the Keeper's goroutines may write to while the test reads it.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

// Write appends p to the buffer.
func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

// String returns what the buffer holds.
func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// TestSettledHostWorkClearedLateResultIgnored answers a git call with its Result, which settles and clears the item's row.
// A second Result for the same id then names no row: the Keeper logs it as an unknown result, and it changes nothing. The
// row stays gone, the caller is answered once, and Config.Owned is not called, since the caller that waited took the first
// Result.
func TestSettledHostWorkClearedLateResultIgnored(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	rig := newDurableRig(t)
	logs := &syncBuffer{}
	keeper := fleetctl.New(fleetctl.Config{
		Store:  rig.store,
		Now:    rig.clock.Now,
		After:  rig.clock.After,
		Logger: slog.New(slog.NewTextHandler(logs, nil)),
		Owned: func(host string, owner fleetctl.Owner, work *fleetv1.Work, result *fleetv1.Result) {
			rig.owned <- ownedCall{host: host, owner: owner, work: work, result: result}
		},
	})
	cancelTake, works, takeErr := startOpenTake(t, keeper)
	answers := startCallHost(fleetctl.WithOwner(ctx, fleetctl.Owner{Epic: "epic-a", Seq: 3}), keeper, gitWork())
	sent := <-works
	id := sent.GetId()
	if !proto.Equal(sent, withID(gitWork(), id)) {
		t.Fatalf("sent %v, want the git Work under its item's id %s", sent, id)
	}
	itemID, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		t.Fatalf("sent id %q is not decimal: %v", id, err)
	}

	first := &fleetv1.Result{Id: id, Ok: true, Detail: "first"}
	reportFrom(t, keeper, reportOf(first))
	if answer := <-answers; answer.err != nil || !proto.Equal(answer.result, first) {
		t.Fatalf("CallHost answered %v, %v, want the Result %v", answer.result, answer.err, first)
	}
	if _, held, err := rig.store.WorkItem(ctx, paneHost, itemID); err != nil || held {
		t.Fatalf("WorkItem %d after its Result = held %t, %v; want the git row gone", itemID, held, err)
	}
	if got := strings.Count(logs.String(), unknownResultLog); got != 0 {
		t.Fatalf("unknown results logged after the first Result = %d, want none", got)
	}

	late := &fleetv1.Result{Id: id, Ok: false, Detail: "late", ResultCode: fleetv1.ResultCode_RESULT_CODE_FAILED}
	reportFrom(t, keeper, reportOf(late))
	if got := strings.Count(logs.String(), unknownResultLog); got != 1 {
		t.Fatalf("unknown results logged after the late Result = %d, want 1", got)
	}
	select {
	case extra := <-answers:
		t.Fatalf("CallHost answered again after the late Result: %v, %v", extra.result, extra.err)
	default:
	}
	if len(rig.owned) != 0 {
		t.Fatalf("Owned was called %d times, want none: the caller that waited took the first Result", len(rig.owned))
	}
	if _, held, err := rig.store.WorkItem(ctx, paneHost, itemID); err != nil || held {
		t.Fatalf("WorkItem %d after the late Result = held %t, %v; want the git row still gone", itemID, held, err)
	}
	if ids := unsettledIDs(t, rig.store); len(ids) != 0 {
		t.Fatalf("unsettled after the late Result = %v, want none", ids)
	}
	endTake(t, cancelTake, takeErr)
}

// unknownResultLog is the message the Keeper logs for a Result that names no unsettled item.
const unknownResultLog = "result for unknown or settled work"

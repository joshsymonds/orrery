package fleetctl_test

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// The fields the v0.86.275 agent reads, from v0.86.275's fleet.proto (`git show v0.86.275:proto/orrery/fleet/v1/fleet.proto`):
// the kinds of Work end at check_folder = 12, the Work id is field 1, the update_orrery kind is field 2, and UpdateOrrery has
// target_build = 1 and argv = 2. A field outside these ranges is one the old agent does not read.
const (
	olderKindFirst   protowire.Number = 1
	olderKindLast    protowire.Number = 12
	olderUpdateFirst protowire.Number = 1
	olderUpdateLast  protowire.Number = 2
	workUpdateField  protowire.Number = 2
)

// fieldsOf walks the top-level fields of the encoded message b, and calls check with the number and the payload of each: the
// bytes of a string or message field. The fields the old agent reads are all length-delimited, so a field of another wire
// type is an error.
func fieldsOf(b []byte, check func(num protowire.Number, payload []byte) error) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
		if typ != protowire.BytesType {
			return fmt.Errorf("field %d has wire type %d, want length-delimited", num, typ)
		}
		payload, m := protowire.ConsumeBytes(b)
		if m < 0 {
			return protowire.ParseError(m)
		}
		b = b[m:]
		if err := check(num, payload); err != nil {
			return err
		}
	}
	return nil
}

// checkFieldRange returns an error when num is outside the fields first to last.
func checkFieldRange(num, first, last protowire.Number) error {
	if num < first || num > last {
		return fmt.Errorf("field %d is outside %d-%d", num, first, last)
	}
	return nil
}

// checkOlderWork returns the error that the v0.86.275 agent ends its stream with on work, and nil when the agent reads work.
// The agent parses the id in decimal, and reads only the fields of its Work and UpdateOrrery.
func checkOlderWork(work *fleetv1.Work) error {
	if _, err := strconv.ParseInt(work.GetId(), 10, 64); err != nil {
		return fmt.Errorf("work id %q is not decimal: %w", work.GetId(), err)
	}
	body, err := proto.Marshal(work)
	if err != nil {
		return fmt.Errorf("marshal work %s: %w", work.GetId(), err)
	}
	return fieldsOf(body, func(num protowire.Number, payload []byte) error {
		if err := checkFieldRange(num, olderKindFirst, olderKindLast); err != nil {
			return fmt.Errorf("work: %w", err)
		}
		if num != workUpdateField {
			return nil
		}
		return fieldsOf(payload, func(num protowire.Number, _ []byte) error {
			if err := checkFieldRange(num, olderUpdateFirst, olderUpdateLast); err != nil {
				return fmt.Errorf("update_orrery: %w", err)
			}
			return nil
		})
	})
}

// olderAgentTake returns the Take callback of the v0.86.275 agent. For each Work it is sent, the callback returns the error
// checkOlderWork gives, which ends the Take as the old agent drops its stream. Otherwise it hands the Work to works and returns
// nil. A send on works waits until the test receives the Work, so the channel's buffer sets how far the callback runs ahead.
func olderAgentTake(works chan<- *fleetv1.Work) func(*fleetv1.TakeResponse) error {
	return func(resp *fleetv1.TakeResponse) error {
		if err := checkOlderWork(resp.GetWork()); err != nil {
			return err
		}
		works <- resp.GetWork()
		return nil
	}
}

// startOlderTake runs a Take of paneHost whose callback is the older agent's, in its own goroutine, and returns the channel
// of the Take's return value.
func startOlderTake(
	ctx context.Context,
	keeper *fleetctl.Keeper,
	works chan<- *fleetv1.Work,
) <-chan error {
	done := make(chan error, 1)
	go func() {
		done <- keeper.Take(ctx, paneHost, olderAgentTake(works))
	}()
	return done
}

// nextWork returns the next Work the older agent was handed. It fails the test when the Take ends first, since the agent then
// dropped its stream without that Work.
func nextWork(t *testing.T, works <-chan *fleetv1.Work, done <-chan error) *fleetv1.Work {
	t.Helper()
	select {
	case work := <-works:
		return work
	case err := <-done:
		t.Fatalf("Take ended with %v before its next Work", err)
	}
	return nil
}

// TestProtocolSkewUpdatesOlderAgent checks what a behind host's older agent is sent. The agent reads only the Work and
// UpdateOrrery fields that v0.86.275 had, and ends its stream on any other. A behind host's Take sends that agent its
// UpdateOrrery in that form and nothing else, and the agent's Take stays open.
func TestProtocolSkewUpdatesOlderAgent(t *testing.T) {
	t.Parallel()
	t.Run("fake_rejects_newer_forms", func(t *testing.T) {
		t.Parallel()
		take := olderAgentTake(make(chan *fleetv1.Work, 1))
		for _, work := range []*fleetv1.Work{
			withID(sessionsWork(), "h1"),
			withID(sessionsWork(), "7"),
		} {
			if err := take(&fleetv1.TakeResponse{Work: work}); err == nil {
				t.Fatalf("the older agent read the Work %s, want an error", work.GetId())
			}
		}
		if err := take(&fleetv1.TakeResponse{Work: updateWork("7", "1111")}); err != nil {
			t.Fatalf("the older agent refused an update with a decimal id: %v", err)
		}
	})

	t.Run("behind_host_update_reaches_older_agent", func(t *testing.T) {
		t.Parallel()
		rig := newPaneRig(t)
		update := queueUpdate(t, rig.keeper, paneHost, "1111")
		// The old Take opens while the host is still ready, and its first send is the update. The works channel is unbuffered,
		// so that send waits until the test receives the update. The Take's pass for the rest of the inbox runs only after the send
		// returns, so it sees the behind heartbeat, which the test reports while the send waits. A follow is stored before the
		// heartbeat, through the store, so it is held back by the behind host's Take as the held send is.
		_, changed := rig.keeper.Ready(paneHost)
		ctx, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)
		works := make(chan *fleetv1.Work)
		done := startOlderTake(ctx, rig.keeper, works)
		<-changed
		heldFollow := queueHeld(t, rig.store, fleetv1.WorkKind_WORK_KIND_FOLLOW, followWork("synthetic-session"))
		reportFrom(t, rig.keeper, protocolHeartbeat(behindProtocol))
		held := queueHeldSend(t, rig.store, "held")

		got := nextWork(t, works, done)
		if _, err := strconv.ParseInt(got.GetId(), 10, 64); err != nil {
			t.Fatalf("first Work id %q is not decimal: %v", got.GetId(), err)
		}
		if got.GetId() != update {
			t.Fatalf(
				"first Work = %s, want the update %s: the held send %s waits while the host is behind",
				got.GetId(),
				update,
				held,
			)
		}
		upd := got.GetUpdateOrrery()
		if upd.GetTargetBuild() != "1111" || !slices.Equal(upd.GetArgv(), testArgv()) {
			t.Fatalf("update = target %q argv %q, want target 1111 and argv %q",
				upd.GetTargetBuild(), upd.GetArgv(), testArgv())
		}
		reportFrom(t, rig.keeper, resultReport(update))
		if ids := unsettledIDs(t, rig.store); !slices.Equal(ids, []string{heldFollow, held}) {
			t.Fatalf("unsettled = %v, want only the follow %s and the held send %s: the update is settled",
				ids, heldFollow, held)
		}

		// A fence queued now is the next Work. The held send and the follow are not sent to a behind host, so the fence comes
		// first.
		fence := queueUpdate(t, rig.keeper, paneHost, "2222")
		got = nextWork(t, works, done)
		if got.GetId() != fence {
			t.Fatalf(
				"Work = %s, want the fence %s: the held send %s or the host work was sent",
				got.GetId(),
				fence,
				held,
			)
		}
		select {
		case err := <-done:
			t.Fatalf("Take ended with %v, want its stream open", err)
		default:
		}
		endTake(t, cancel, done)

		// The old Take ends before the heartbeat that matches the protocol. Reporting that heartbeat while the old Take is open
		// would wake it to send the held send and the follow, and the agent ends its stream on the follow's kind, which it does not read.
		reportFrom(t, rig.keeper, protocolHeartbeat(fleetctl.ProtocolVersion))
		updatedCtx, updatedCancel := context.WithCancel(t.Context())
		t.Cleanup(updatedCancel)
		updatedWorks, updatedDone := runTake(updatedCtx, rig.keeper)
		if first := <-updatedWorks; first.GetId() != heldFollow {
			t.Fatalf(
				"Work after the match = %s, want the held follow %s before the held send %s",
				first.GetId(),
				heldFollow,
				held,
			)
		}
		if second := <-updatedWorks; second.GetId() != held {
			t.Fatalf("Work after the follow = %s, want the held send %s", second.GetId(), held)
		}
		endTake(t, updatedCancel, updatedDone)
	})
}

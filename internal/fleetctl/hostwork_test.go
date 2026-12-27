package fleetctl_test

import (
	"context"
	"strconv"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// sessionsWork returns the Work of a sessions host-work kind, without an id. A CallHost of it waits without a bound.
func sessionsWork() *fleetv1.Work {
	return &fleetv1.Work{Kind: &fleetv1.Work_Sessions{Sessions: &fleetv1.Sessions{}}}
}

// startCallHost runs a CallHost of work on paneHost in its own goroutine, and returns the channel its answer comes on.
func startCallHost(ctx context.Context, keeper *fleetctl.Keeper, work *fleetv1.Work) <-chan callAnswer {
	answers := make(chan callAnswer, 1)
	go func() {
		result, err := keeper.CallHost(ctx, paneHost, work)
		answers <- callAnswer{result: result, err: err}
	}()
	return answers
}

// TestHostWorkCallAnswers checks that CallHost stores its host-work Work as an inbox item, sends it on the host's open Take under
// the item's id in decimal, and answers with the Result the host reports for that id. CallHost never asks for a timer.
func TestHostWorkCallAnswers(t *testing.T) {
	t.Parallel()
	rig := newPaneRig(t)
	cancelTake, works, takeErr := startOpenTake(t, rig.keeper)
	answers := startCallHost(t.Context(), rig.keeper, sessionsWork())

	sent := <-works
	id := sent.GetId()
	if _, err := strconv.ParseInt(id, 10, 64); err != nil {
		t.Fatalf("sent id %q is not decimal: %v", id, err)
	}
	if !proto.Equal(sent, withID(sessionsWork(), id)) {
		t.Fatalf("sent %v, want the sessions Work under its item's id %s", sent, id)
	}
	if ids := unsettledIDs(t, rig.store); len(ids) != 1 || ids[0] != id {
		t.Fatalf("unsettled while the call waits = %v, want its one item %s", ids, id)
	}
	want := &fleetv1.Result{Id: id, Ok: true, Detail: "two sessions"}
	reportFrom(t, rig.keeper, reportOf(want))
	answer := <-answers
	if answer.err != nil {
		t.Fatalf("CallHost: %v", answer.err)
	}
	if !proto.Equal(answer.result, want) {
		t.Fatalf("CallHost answered %v, want the Result %v", answer.result, want)
	}
	// The answer comes after CallHost has passed its wait, so a timer it would have started is already on the channel.
	select {
	case timer := <-rig.timers:
		t.Fatalf("CallHost started a timer of %v for a sessions item, want none", timer.duration)
	default:
	}
	endTake(t, cancelTake, takeErr)
}

// fileWork returns the Work of a file host-work kind, without an id. A CallHost of it waits without a bound.
func fileWork() *fleetv1.Work {
	return &fleetv1.Work{Kind: &fleetv1.Work_File{File: &fleetv1.File{}}}
}

// TestHostWorkRunEndsCancelSent checks that a host-work item its host's open Take already sent is canceled on the host too: when
// its caller stops waiting for it, a cancel Work that names it is sent on that Take, and the caller gets no Result. A file item
// starts no timer either.
func TestHostWorkRunEndsCancelSent(t *testing.T) {
	t.Parallel()
	t.Run("caller_ctx_ends_after_send", func(t *testing.T) {
		t.Parallel()
		rig := newPaneRig(t)
		cancelTake, works, takeErr := startOpenTake(t, rig.keeper)
		ctx, cancel := context.WithCancel(t.Context())
		answers := startCallHost(ctx, rig.keeper, gitWork())
		sent := <-works
		cancel()
		if unavailable := unavailableOf(t, (<-answers).err); unavailable.Host != paneHost {
			t.Fatalf("UnavailableError names host %s, want %s", unavailable.Host, paneHost)
		}
		if got := <-works; got.GetCancel() == nil || got.GetCancel().GetWork() != sent.GetId() {
			t.Fatalf("next Work = %v, want a cancel that names item %s", got, sent.GetId())
		}
		endTake(t, cancelTake, takeErr)
	})
	t.Run("file_has_no_timer_after_send", func(t *testing.T) {
		t.Parallel()
		rig := newPaneRig(t)
		cancelTake, works, takeErr := startOpenTake(t, rig.keeper)
		answers := startCallHost(t.Context(), rig.keeper, fileWork())
		sent := <-works
		reportFrom(t, rig.keeper, reportOf(&fleetv1.Result{Id: sent.GetId(), Ok: true, Detail: "file"}))
		if answer := <-answers; answer.err != nil {
			t.Fatalf("CallHost: %v", answer.err)
		}
		// The answer comes after CallHost has passed its wait, so a timer it would have started is already on the channel.
		select {
		case timer := <-rig.timers:
			t.Fatalf("CallHost started a timer of %v for a file item, want none", timer.duration)
		default:
		}
		endTake(t, cancelTake, takeErr)
	})
	t.Run("late_result_reaches_no_caller", func(t *testing.T) {
		t.Parallel()
		rig := newPaneRig(t)
		cancelTake, works, takeErr := startOpenTake(t, rig.keeper)
		ctx, cancel := context.WithCancel(t.Context())
		answers := startCallHost(ctx, rig.keeper, sessionsWork())
		sent := <-works
		cancel()
		unavailableOf(t, (<-answers).err)
		if got := <-works; got.GetCancel() == nil || got.GetCancel().GetWork() != sent.GetId() {
			t.Fatalf("next Work = %v, want a cancel that names item %s", got, sent.GetId())
		}
		// The host answers the canceled item late. No caller waits for it, so the Result reaches none, and a fresh call answers
		// with its own Result.
		reportFrom(t, rig.keeper, reportOf(&fleetv1.Result{Id: sent.GetId(), Ok: true, Detail: "late"}))
		fresh := startCallHost(t.Context(), rig.keeper, sessionsWork())
		freshSent := <-works
		want := &fleetv1.Result{Id: freshSent.GetId(), Ok: true, Detail: "fresh"}
		reportFrom(t, rig.keeper, reportOf(want))
		if answer := <-fresh; answer.err != nil || !proto.Equal(answer.result, want) {
			t.Fatalf("fresh CallHost = %v, %v, want the Result %v", answer.result, answer.err, want)
		}
		endTake(t, cancelTake, takeErr)
	})
}

func TestCallForConversationImage(t *testing.T) {
	t.Parallel()
	rig := newPaneRig(t)
	cancelTake, works, takeErr := startOpenTake(t, rig.keeper)
	work := fileWork()
	work.GetFile().File = &fleetv1.FileSpec{
		Operation: fleetv1.FileOperation_FILE_OPERATION_READ_ROOTED, Root: "/project", Name: "shot.png", MaxBytes: 1024,
	}
	answers := startCall(t.Context(), rig.keeper, work)
	select {
	case sent := <-works:
		if !proto.Equal(sent, withID(work, sent.GetId())) {
			t.Fatalf("sent %v", sent)
		}
		reportFrom(t, rig.keeper, reportOf(&fleetv1.Result{Id: sent.GetId(), Ok: true,
			Answer: &fleetv1.Result_File{File: &fleetv1.FileAnswer{Data: []byte("image")}},
		}))
	case answer := <-answers:
		t.Fatalf("call returned before the read: %v", answer.err)
	}
	answer := <-answers
	if answer.err != nil || string(answer.result.GetFile().GetData()) != "image" {
		t.Fatalf("response = %v, %v", answer.result, answer.err)
	}
	endTake(t, cancelTake, takeErr)
}

// A scheduled transfer, stage or probe is authorized against the connection
// that supplied the target identity. Ordinary work still follows a new Take.
func TestPinnedHostWork(t *testing.T) {
	t.Parallel()
	rig := newPaneRig(t)
	cancel, works, done := startOpenTake(t, rig.keeper)
	defer cancel()
	ctx, stop, err := rig.keeper.PinTake(t.Context(), paneHost)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	answers := startCallHost(ctx, rig.keeper, fileWork())
	sent := <-works
	if sent.GetFile() == nil {
		t.Fatal(sent)
	}
	// Replace the open stream without first going offline. A second Take
	// must not inherit the unsettled file, even before cancellation runs.
	next, finish := runTake(t.Context(), rig.keeper)
	endTake(t, cancel, done)
	ordinary := startCallHost(t.Context(), rig.keeper, sessionsWork())
	for {
		select {
		case err := <-finish:
			t.Fatal("replacement ended", err)
		case got := <-next:
			if got.GetFile() != nil {
				t.Fatal("replayed transfer to replacement", got)
			}
			reportFrom(t, rig.keeper, resultReport(got.GetId()))
			if got.GetSessions() != nil {
				if answer := <-ordinary; answer.err != nil {
					t.Fatal(answer.err)
				}
				if answer := <-answers; answer.err == nil {
					t.Fatal("lost transfer reported success")
				}
				if _, err := rig.keeper.CallHost(ctx, paneHost, sessionsWork()); err == nil {
					t.Fatal("accepted a new call authorized on the old Take")
				}
				return
			}
		}
	}
}

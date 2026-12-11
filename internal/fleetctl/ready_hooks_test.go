package fleetctl_test

import (
	"context"
	"io"
	"testing"
)

// TestReadyHooksEveryRegisteredHookIsCalled checks that OnReady adds a hook rather than replacing one: with two hooks
// registered, a Take that opens for a host calls both with that host, and after OnReady(nil) a Take calls neither. A queued
// update is the signal that the Take is open: a Work is sent only after its hooks were called. The test waits only on channels.
func TestReadyHooksEveryRegisteredHookIsCalled(t *testing.T) {
	t.Parallel()
	keeper, _, _ := testKeeper(t, io.Discard)
	first := make(chan string, 2)
	second := make(chan string, 2)
	keeper.OnReady(func(host string) { first <- host })
	keeper.OnReady(func(host string) { second <- host })

	queued := queueUpdate(t, keeper, "c", "1111")
	ctx, cancel := context.WithCancel(t.Context())
	got, done := startTake(ctx, keeper, "c")
	if work := <-got; work.GetId() != queued {
		t.Fatalf("Work = %v, want item %s, so the Take was open", work, queued)
	}
	select {
	case host := <-first:
		if host != "c" {
			t.Fatalf("first hook called with %q, want c", host)
		}
	default:
		t.Fatal("first hook was not called before the Take sent its Work")
	}
	select {
	case host := <-second:
		if host != "c" {
			t.Fatalf("second hook called with %q, want c", host)
		}
	default:
		t.Fatal("second hook was not called before the Take sent its Work")
	}
	if _, err := keeper.Report(t.Context(), "c", resultReport(queued)); err != nil {
		t.Fatalf("Report the Result of %s: %v", queued, err)
	}
	cancel()
	<-done

	keeper.OnReady(nil)
	next := queueUpdate(t, keeper, "c", "2222")
	again, cancelAgain := context.WithCancel(t.Context())
	gotAgain, doneAgain := startTake(again, keeper, "c")
	if work := <-gotAgain; work.GetId() != next {
		t.Fatalf("Work = %v, want item %s, so the second Take was open", work, next)
	}
	select {
	case host := <-first:
		t.Fatalf("a cleared first hook was called with %q", host)
	case host := <-second:
		t.Fatalf("a cleared second hook was called with %q", host)
	default:
	}
	cancelAgain()
	<-doneAgain
}

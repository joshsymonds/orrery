package fleettest

import (
	"context"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
)

// blockingSends is the Panes handler of the undelivered test. Its SendText counts each call, signals entered, and then
// waits until its ctx ends, so a send is in progress on the agent when the agent stops.
type blockingSends struct {
	orreryv1connect.UnimplementedPanesHandler
	calls   atomic.Int32
	entered chan struct{}
}

// SendText counts the call, signals entered, and fails once its ctx ends.
func (p *blockingSends) SendText(ctx context.Context, _ *connect.Request[orreryv1.SendTextRequest]) (
	*connect.Response[orreryv1.SendTextResponse], error,
) {
	p.calls.Add(1)
	p.entered <- struct{}{}
	<-ctx.Done()
	return nil, connect.NewError(connect.CodeCanceled, ctx.Err())
}

// TestNodeAnswersOnceInterruptedSendIsUndelivered checks that a send the agent began, and stopped before its answer, is
// answered INTERRUPTED once the agent restarts, and that the controller passes that failed Result to Undelivered when no
// caller waits for the send. The send's caller gives up after CallTimeout, while the agent is still sending the text, so
// the caller is gone when the Result lands. The text is sent once in all.
func TestNodeAnswersOnceInterruptedSendIsUndelivered(t *testing.T) {
	panes := &blockingSends{entered: make(chan struct{}, 4)}
	fleet := StartWith(t, Options{Panes: panes}, "a")

	type sent struct {
		queued bool
		result *fleetv1.Result
		err    error
	}
	answered := make(chan sent, 1)
	work := &fleetv1.Work{Kind: &fleetv1.Work_SendText{SendText: &orreryv1.SendTextRequest{Pane: "%3", Text: "hello"}}}
	go func() {
		_, queued, result, err := fleet.Keeper.Send(t.Context(), "a", work)
		answered <- sent{queued: queued, result: result, err: err}
	}()
	<-panes.entered
	fleet.AdvanceClock(fleetctl.CallTimeout)
	got := <-answered
	if got.err != nil || !got.queued || got.result != nil {
		t.Fatalf("Send = queued %t, result %v, err %v; want it queued with no result once CallTimeout passes",
			got.queued, got.result, got.err)
	}

	fleet.StopAgent(t, "a")
	fleet.RestartAgent(t, "a")
	host, undelivered, result := fleet.AwaitUndelivered()
	if host != "a" {
		t.Errorf("Undelivered host = %q, want a", host)
	}
	if undelivered.GetKind() == nil || undelivered.GetSendText() == nil {
		t.Errorf("Undelivered work = %v, want the send_text it was queued as", undelivered)
	}
	if result.GetOk() || result.GetResultCode() != fleetv1.ResultCode_RESULT_CODE_INTERRUPTED {
		t.Errorf("Undelivered result = %v, want a failed result with result_code INTERRUPTED", result)
	}
	if n := panes.calls.Load(); n != 1 {
		t.Errorf("SendText was called %d times in all, want once", n)
	}
}

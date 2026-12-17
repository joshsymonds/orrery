package enginehost

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

type ruledClearHost struct {
	*managedHost
	delay  time.Duration
	clears int
}

func (*ruledClearHost) KillLeftovers(string) error { return nil }

func (h *ruledClearHost) Clear(ctx context.Context, _ string) error {
	h.clears++
	select {
	case <-time.After(h.delay):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (h *ruledClearHost) wait(t *testing.T, ruling *grants.RunStop) (*gateStop, error) {
	t.Helper()
	h.stop = make(chan struct{})
	call := &gateCall{stop: make(chan *grants.RunStop, 1), ended: make(chan struct{})}
	start := time.Now()
	call.cancel = func() {
		if time.Since(start) < min(h.delay, fleetctl.OfflineAfter) {
			t.Error("released the grant before the clear finished")
		}
		close(call.ended)
	}
	call.stop <- ruling
	plan := gatePlan{host: h, dir: "holder", tail: gateTailDefault}
	held := grants.Grant{ID: ruling.Grant}
	_, stop, err := gateWaitEnd(t.Context(), managedHolder{wait: h.stop}, call, held, plan)
	return stop, err
}

// A stop arrives before the child exits. The node confirms the clear just
// after the short cleanup deadline, with the grant still held.
func TestRuledGateClearLateAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		exit := hostexec.Exit{Reason: hostexec.ReasonStopped, Code: -1, Stdout: "child dump"}
		host := &ruledClearHost{managedHost: &managedHost{record: &exit}, delay: clearTimeout + time.Second}
		ruling := &grants.RunStop{Grant: "grant", End: true, Reason: "stalled check"}
		start := time.Now()
		stop, err := host.wait(t, ruling)
		if err != nil {
			t.Fatalf("lost stop after %d clears: %v", host.clears, err)
		}
		if stop == nil || stop.ruling != ruling || stop.record == nil || host.clears != 1 ||
			time.Since(start) != host.delay {
			t.Fatalf("stop %v, clears %d, elapsed %v", stop, host.clears, time.Since(start))
		}
		result := gateRuledEndResult(*stop, 0)
		if result.stopReason != ruling.Reason || result.Stdout != exit.Stdout || result.Exit != -1 || !result.TimedOut {
			t.Fatalf("missing stop evidence: %+v", result)
		}
	})
}

func TestRuledGateClearOffline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		host := &ruledClearHost{managedHost: &managedHost{}, delay: 2 * fleetctl.OfflineAfter}
		start := time.Now()
		stop, err := host.wait(t, &grants.RunStop{Grant: "grant", End: true})
		if stop != nil {
			t.Fatal("returned a usable stop without confirmed cleanup")
		}
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != fleetctl.OfflineAfter || host.clears != 1 {
			t.Fatalf("clears %d, elapsed %v, error %v", host.clears, time.Since(start), err)
		}
	})
}

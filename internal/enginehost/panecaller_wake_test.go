package enginehost_test

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleettest"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// Synthetic values only. The controller, the agent of host b and the tmux socket are invented.
const (
	wakeController = "ctl"
	wakeHostB      = "b"
	// wakeColumn is the server column of the pane rows that the tests' tmux socket's panes have.
	wakeColumn = "-S /tmp/tmux-1000/orrery"
	// wakeEvent is the id of the caller event the tests send, and wakeText its text.
	wakeEvent = "step:synthetic-step"
	wakeText  = "synthetic text"
)

// wakeStamp is the unix second of each store write and each send of the wake tests.
const wakeStamp = 1700000000

// wakeNow returns the time of each store write and each send of the wake tests.
func wakeNow() time.Time { return time.Unix(wakeStamp, 0) }

// wakeCall is one wake a pane spy was asked for.
type wakeCall struct {
	server, pane, text string
}

// paneSpy is a pane waker that records each wake it is asked for, and types into each pane it is asked to.
type paneSpy struct {
	// mu guards calls, which an agent's goroutine appends to.
	mu    sync.Mutex
	calls []wakeCall
}

// WakePane records the wake, and reports that the pane was idle to take it.
func (p *paneSpy) WakePane(_ context.Context, server, pane, text string) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, wakeCall{server: server, pane: pane, text: text})
	return true, nil
}

// recorded returns the wakes the spy was asked for, in order.
func (p *paneSpy) recorded() []wakeCall {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]wakeCall(nil), p.calls...)
}

// wakeStore opens a migrated store file at a temporary path. The store closes at cleanup.
func wakeStore(t *testing.T) *store.Store {
	t.Helper()
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	st, err := store.Open(t.Context(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return st
}

// syncWakePanes syncs pane %3 of wakeColumn under host b and again under host ctl, as two rows with the ids b-3 and
// ctl-3. It fails the test on error.
func syncWakePanes(t *testing.T, st *store.Store) {
	t.Helper()
	for _, host := range []string{wakeHostB, wakeController} {
		panes := []store.Pane{{ID: host + "-3", Pane: "%3"}}
		if err := st.SyncServer(t.Context(), host, wakeColumn, panes, wakeNow()); err != nil {
			t.Fatalf("SyncServer under host %s: %v", host, err)
		}
	}
}

// wakeSender returns a CallerSender over st that wakes panes through wake and refuses every headless delivery.
func wakeSender(
	t *testing.T, st *store.Store, wake func(context.Context, string, string, string, string) (bool, error),
) *enginehost.CallerSender {
	t.Helper()
	return enginehost.NewCallerSender(enginehost.CallerSenderConfig{
		Deliver: func(context.Context, enginehost.DeliverRequest) error {
			t.Error("a pane caller received a headless delivery")
			return nil
		},
		WakePane:    wake,
		SessionHost: st.SessionHost,
		Store:       st,
		Now:         wakeNow,
	})
}

// sendWake sends wakeEvent through sender to the caller in pane %3 of host, and requires that the send finished the
// event. It fails the test on error.
func sendWake(t *testing.T, sender *enginehost.CallerSender, host string) {
	t.Helper()
	caller := store.CallerSession{ID: host + "-3", Server: wakeColumn, Pane: "%3"}
	finished, err := sender.Send(t.Context(), caller, wakeEvent, wakeText)
	if err != nil {
		t.Fatalf("Send to host %s: %v", host, err)
	}
	if !finished {
		t.Fatalf("Send to host %s reported the event unfinished", host)
	}
}

// requireWake requires that calls is one wake of pane %3 on wakeColumn that carries wakeText.
func requireWake(t *testing.T, calls []wakeCall) {
	t.Helper()
	if len(calls) != 1 || calls[0].server != wakeColumn || calls[0].pane != "%3" ||
		!strings.Contains(calls[0].text, wakeText) {
		t.Fatalf("wakes = %+v, want one of pane %%3 on %q with %q", calls, wakeColumn, wakeText)
	}
}

// TestPaneCallerWakeReachesHostAgent sends an event to a caller in host b's pane %3 through a HostPaneWake. It wakes the
// pane through host b's agent, and the controller's own pane waker records nothing.
func TestPaneCallerWakeReachesHostAgent(t *testing.T) {
	t.Parallel()
	st := wakeStore(t)
	syncWakePanes(t, st)
	agentPane := &paneSpy{}
	controllerPane := &paneSpy{}
	fleet := fleettest.StartWith(t, fleettest.Options{WakePane: agentPane.WakePane}, wakeHostB)
	sender := wakeSender(t, st, enginehost.HostPaneWake(
		wakeController, controllerPane.WakePane, map[string]enginehost.PaneWaker{wakeHostB: fleet.Holders[wakeHostB]},
	))

	sendWake(t, sender, wakeHostB)
	requireWake(t, agentPane.recorded())
	if calls := controllerPane.recorded(); len(calls) != 0 {
		t.Fatalf("controller's pane waker calls = %+v, want none", calls)
	}
}

// TestPaneCallerWakeControllerPaneLocal sends an event to a caller in the controller's pane %3. It wakes that pane
// through the local waker only, and the agent of host b records nothing.
func TestPaneCallerWakeControllerPaneLocal(t *testing.T) {
	t.Parallel()
	st := wakeStore(t)
	syncWakePanes(t, st)
	local := &paneSpy{}
	agent := &paneSpy{}
	sender := wakeSender(t, st, enginehost.HostPaneWake(
		wakeController, local.WakePane, map[string]enginehost.PaneWaker{wakeHostB: agent},
	))

	sendWake(t, sender, wakeController)
	requireWake(t, local.recorded())
	if calls := agent.recorded(); len(calls) != 0 {
		t.Fatalf("agent of %s wake calls = %+v, want none", wakeHostB, calls)
	}
}

// TestPaneCallerWakeUnknownHostFails sends a wake to a pane caller on a host that is neither the controller nor an
// agent. The send fails naming that host, no waker is called, and the event is not marked.
func TestPaneCallerWakeUnknownHostFails(t *testing.T) {
	t.Parallel()
	st := wakeStore(t)
	syncWakePanes(t, st)
	const ghost = "ghost"
	ghostPanes := []store.Pane{{ID: ghost + "-3", Pane: "%3"}}
	if err := st.SyncServer(t.Context(), ghost, wakeColumn, ghostPanes, wakeNow()); err != nil {
		t.Fatalf("SyncServer under host %s: %v", ghost, err)
	}
	local := &paneSpy{}
	agent := &paneSpy{}
	sender := wakeSender(t, st, enginehost.HostPaneWake(
		wakeController, local.WakePane, map[string]enginehost.PaneWaker{wakeHostB: agent},
	))
	caller := store.CallerSession{ID: ghost + "-3", Server: wakeColumn, Pane: "%3"}

	finished, err := sender.Send(t.Context(), caller, wakeEvent, wakeText)
	if err == nil || !strings.Contains(err.Error(), ghost) {
		t.Fatalf("Send to host %s = %v, %v; want an error naming it", ghost, finished, err)
	}
	if finished {
		t.Fatalf("Send to host %s reported the event finished", ghost)
	}
	if calls := local.recorded(); len(calls) != 0 {
		t.Fatalf("controller's pane waker calls = %+v, want none", calls)
	}
	if calls := agent.recorded(); len(calls) != 0 {
		t.Fatalf("agent of %s wake calls = %+v, want none", wakeHostB, calls)
	}
	marked, err := st.CallerEventMarked(t.Context(), wakeEvent, caller.ID)
	if err != nil {
		t.Fatalf("CallerEventMarked: %v", err)
	}
	if marked {
		t.Fatalf("event %s marked delivered to %s, want no mark", wakeEvent, caller.ID)
	}
}

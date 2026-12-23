package main

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/tmuxctl"
)

// Synthetic values only. The step and the pane are invented. The sessions run the engine host's fake claude, which
// answers a plain prompt with "fake reply n", and which answers HANG with a turn that runs until an interrupt.
const (
	eventWakeStep      = "wake-wiring-step"
	eventWakeStepEvent = "step:" + eventWakeStep
	eventWakePaneID    = "orrery-wake-pane"
	// eventWakeSignals sizes the channel each pass count fills, so a round never waits on a test that is not reading it.
	eventWakeSignals = 64
	// eventWakeRounds bounds the caller-event rounds a test awaits for a mark.
	eventWakeRounds = 1000
)

// eventWakeRig holds the seams an event-wake test starts its host with: the channel each caller-event pass sends on
// when it returns, and the function that replaces the pane wake of the controller's node, which nil leaves as it is.
type eventWakeRig struct {
	passed   chan struct{}
	wakePane func(ctx context.Context, server, pane, text string) (bool, error)
}

// startEventWakeHost starts a --sessions host over st, whose sessions run the fake claude. Its retry timer never fires,
// so a retry cannot mask a wake, and each caller-event pass sends on rig.passed when it returns. The host stops at
// cleanup. The returned stop ends it early, once, so a test that ends the host itself leaves none running on failure.
func startEventWakeHost(
	t *testing.T, st *store.Store, getenv func(string) string, path string, rig eventWakeRig,
) (*sessionHost, func() error) {
	t.Helper()
	// The fake sessions inherit the process's environment. Keep them off the configuration of whoever runs the tests.
	t.Setenv("XDG_CONFIG_HOME", getenv("XDG_CONFIG_HOME"))
	opts := options{
		socket:            filepath.Join(filepath.Dir(path), "orreryd.sock"),
		claude:            testClaude(t),
		sessionShell:      testShell(t),
		callerEventPassed: func() { rig.passed <- struct{}{} },
		callerEventTimer:  neverFiringTimer,
		callerWakePane:    rig.wakePane,
	}
	opts.fleet = controllerNodeFleet(t, st, wiringHost, opts, getenv)
	host, err := startSessions(t.Context(), opts, wiringHost, st, nil, slog.New(slog.DiscardHandler), getenv)
	if err != nil {
		t.Fatalf("startSessions: %v", err)
	}
	stop := sync.OnceValue(host.stop)
	t.Cleanup(func() {
		if err := stop(); err != nil {
			t.Errorf("stop sessions: %v", err)
		}
	})
	return host, stop
}

// startSession starts a headless session on prompt in a directory of its own, and returns its id. Its turn runs on
// after the call returns.
func startSession(t *testing.T, host *sessionHost, prompt string) string {
	t.Helper()
	id, err := host.manager.Start(t.Context(), enginehost.StartRequest{Dir: t.TempDir(), Prompt: prompt})
	if err != nil {
		t.Fatalf("start session on %q: %v", prompt, err)
	}
	return id
}

// awaitEngineBlock waits until the stored history of session id holds an engine block whose payload carries text.
func awaitEngineBlock(t *testing.T, path, id, text string) {
	t.Helper()
	what := fmt.Sprintf("session %s stores the block %q", id, text)
	awaitHistory(t, path, id, what, func(h store.EngineHistory) bool {
		for _, event := range h.Events {
			if event.Kind == store.EventEngineBlock && strings.Contains(event.Payload, text) {
				return true
			}
		}
		return false
	})
}

// eventWakeMarked reports whether the end of eventWakeStep is marked delivered to session.
func eventWakeMarked(t *testing.T, st *store.Store, session string) bool {
	t.Helper()
	marked, err := st.CallerEventMarked(t.Context(), eventWakeStepEvent, session)
	if err != nil {
		t.Fatalf("read mark of %s for %s: %v", eventWakeStepEvent, session, err)
	}
	return marked
}

// awaitMarked awaits caller-event rounds until the end of eventWakeStep is marked delivered to session. A round ends
// once its pass has returned, so a mark that the round wrote is in the store by the time the round's signal is received.
// The rounds come from the wakes the test's own writes and sessions make, and the test sends none.
func awaitMarked(t *testing.T, st *store.Store, passed <-chan struct{}, session string) {
	t.Helper()
	for rounds := 0; !eventWakeMarked(t, st, session); rounds++ {
		if rounds == eventWakeRounds {
			t.Fatalf("event %s not marked delivered to %s after %d caller-event rounds",
				eventWakeStepEvent, session, eventWakeRounds)
		}
		awaitCallerRound(passed)
	}
}

// stopStepUnder stores the step eventWakeStep under caller, then stops it through the host's Steps. The step has no
// loop, so the stop ends it, stores the end and reports it to the Steps' stored wake, which the test relies on.
func stopStepUnder(t *testing.T, st *store.Store, host *sessionHost, caller store.Caller) {
	t.Helper()
	add := store.StepAdd{
		ID: eventWakeStep, Agent: "implementer", Prompt: "do it", Caller: caller, Host: wiringHost,
	}
	if err := st.ApplyEngine(t.Context(), []store.EngineOp{add}, time.Unix(callerEventStamp, 0)); err != nil {
		t.Fatalf("store step %s: %v", eventWakeStep, err)
	}
	if err := host.steps.Stop(t.Context(), eventWakeStep); err != nil {
		t.Fatalf("stop step %s: %v", eventWakeStep, err)
	}
}

// ownerSay sends the owner's words to session id, with a prompt id of its own, so the session's turn runs.
func ownerSay(t *testing.T, host *sessionHost, id string) {
	t.Helper()
	req := enginehost.SayRequest{ID: id, Text: "owner words", PromptID: "p-owner"}
	if err := host.manager.Say(t.Context(), req); err != nil {
		t.Fatalf("Say to %s: %v", id, err)
	}
}

// TestStepEndPushWiringStoredEndDelivers checks that a step end stored through the host's Steps after the start reaches
// its idle headless caller. The step's stop stores the end, and the Steps' stored wake delivers it, with no wake from
// the test.
func TestStepEndPushWiringStoredEndDelivers(t *testing.T) {
	st, getenv, path := openSessionStorePath(t)
	passed := make(chan struct{}, eventWakeSignals)
	host, stop := startEventWakeHost(t, st, getenv, path, eventWakeRig{passed: passed})
	awaitCallerRound(passed)

	caller := startSession(t, host, "hi")
	awaitTurnDone(t, path, caller)
	stopStepUnder(t, st, host, store.Caller{Session: caller})
	awaitMarked(t, st, passed, caller)

	if err := stop(); err != nil {
		t.Fatalf("stop sessions: %v", err)
	}
}

// TestStepEndPushWiringQuietCallerAfterSay checks that a step end held by a caller the owner interrupted, and has not
// spoken to since, is sent once the owner's Say clears the quiet, with no wake from the test. The step's stop writes
// the end while the caller is quiet, so its round holds the end, and the Say's wake sends it.
func TestStepEndPushWiringQuietCallerAfterSay(t *testing.T) {
	st, getenv, path := openSessionStorePath(t)
	passed := make(chan struct{}, eventWakeSignals)
	host, stop := startEventWakeHost(t, st, getenv, path, eventWakeRig{passed: passed})
	awaitCallerRound(passed)

	caller := startSession(t, host, "HANG")
	awaitEngineBlock(t, path, caller, "fake hanging 1")
	if err := host.manager.Interrupt(t.Context(), caller); err != nil {
		t.Fatalf("Interrupt: %v", err)
	}
	awaitTurnDone(t, path, caller)
	stopStepUnder(t, st, host, store.Caller{Session: caller})
	awaitCallerRound(passed)
	if eventWakeMarked(t, st, caller) {
		t.Fatalf("step end marked while the owner's interrupt keeps its caller quiet")
	}

	ownerSay(t, host, caller)
	awaitMarked(t, st, passed, caller)

	if err := stop(); err != nil {
		t.Fatalf("stop sessions: %v", err)
	}
}

// TestStepEndPushWiringStoppedCallerAfterResume checks that a step end held by a caller that is stopped is sent once
// the caller is resumed, with no wake from the test. The step's stop writes the end while the caller is stopped, so its
// round holds the end. The owner's Say resumes the stopped session from its row, so the session goes live and the end
// is sent.
func TestStepEndPushWiringStoppedCallerAfterResume(t *testing.T) {
	st, getenv, path := openSessionStorePath(t)
	passed := make(chan struct{}, eventWakeSignals)
	host, stop := startEventWakeHost(t, st, getenv, path, eventWakeRig{passed: passed})
	awaitCallerRound(passed)

	caller := startSession(t, host, "hi")
	awaitTurnDone(t, path, caller)
	if err := host.manager.Stop(t.Context(), caller); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	stopStepUnder(t, st, host, store.Caller{Session: caller})
	awaitCallerRound(passed)
	if eventWakeMarked(t, st, caller) {
		t.Fatalf("step end marked for a stopped caller that received nothing")
	}

	ownerSay(t, host, caller)
	awaitMarked(t, st, passed, caller)

	if err := stop(); err != nil {
		t.Fatalf("stop sessions: %v", err)
	}
}

// TestStepEndPushWiringPaneStopFrame checks that a step end held by a working pane caller is sent once the controller's
// node reports the pane done, which wakes delivery with no wake from the test. The pane's transitions reach the relay
// through observeRemote, the one path every host's pane takes, and the pane's keys go through a seam that reports the
// pane idle only when its state option reads done.
func TestStepEndPushWiringPaneStopFrame(t *testing.T) {
	st, getenv, path := openSessionStorePath(t)
	passed := make(chan struct{}, eventWakeSignals)
	sent := make(chan string, eventWakeSignals)
	_, client, pane := startPane(t, t.TempDir())
	wakePane := func(ctx context.Context, _, target, text string) (bool, error) {
		state, _, err := client.PaneOption(ctx, target, protocol.OptionState)
		if err != nil {
			return false, fmt.Errorf("read %s of pane %s: %w", protocol.OptionState, target, err)
		}
		if state != string(protocol.StateDone) {
			return false, nil
		}
		sent <- text
		return true, nil
	}
	host, stop := startEventWakeHost(t, st, getenv, path, eventWakeRig{passed: passed, wakePane: wakePane})
	awaitCallerRound(passed)

	hub := newNoticeHostRelay(t, newPaneSinks(noticeHostStart))
	publishCallerWake(&hub.callerWake, host)
	socket, err := client.Run(t.Context(), "display", "-p", "#{socket_path}")
	if err != nil {
		t.Fatalf("display socket_path: %v", err)
	}
	server := tmuxctl.Server{Socket: strings.TrimSpace(socket)}.Column()
	row := store.Pane{ID: eventWakePaneID, Pane: pane}
	if err := st.SyncPane(t.Context(), server, row, time.Unix(callerEventStamp, 0)); err != nil {
		t.Fatalf("sync pane %s: %v", pane, err)
	}

	working := remoteEvent(paneHost, protocol.StateWaiting, protocol.StateWorking)
	working.Pane.Pane = pane
	hub.observeRemote(t.Context(), paneHost, working)
	stopStepUnder(t, st, host, store.Caller{Server: server, Pane: pane})
	awaitCallerRound(passed)
	if eventWakeMarked(t, st, eventWakePaneID) {
		t.Fatalf("step end marked while its pane was working")
	}

	setPaneState(t, client, pane, protocol.StateDone)
	done := remoteEvent(paneHost, protocol.StateWorking, protocol.StateDone)
	done.Pane.Pane = pane
	hub.observeRemote(t.Context(), paneHost, done)
	awaitMarked(t, st, passed, eventWakePaneID)
	if text := <-sent; !strings.Contains(text, eventWakeStepEvent) {
		t.Fatalf("pane woken with %q, want the step end block", text)
	}

	if err := stop(); err != nil {
		t.Fatalf("stop sessions: %v", err)
	}
}

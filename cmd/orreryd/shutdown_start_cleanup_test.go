package main

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// unansweredRemoval is a host that stops answering once a step's worktree exists: the caller goes as its add returns, so
// the start fails on the new worktree, and the removal that follows gets no answer, as a call on a host whose Take has
// ended gets none. The removal returns only when its ctx ends.
type unansweredRemoval struct {
	hostexec.Host

	callerGoes context.CancelFunc
	removing   chan struct{}
}

func (h unansweredRemoval) Git(ctx context.Context, call hostexec.GitCall) ([]byte, error) {
	switch {
	case len(call.Args) < 2 || call.Args[0] != "worktree":
	case call.Args[1] == "add":
		defer h.callerGoes()
	case call.Args[1] == "remove":
		close(h.removing)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return h.Host.Git(ctx, call)
}

// TestShutdownEndsTheCleanupOfARefusedStart checks that orreryd's shutdown returns while a flow drive is removing the
// worktree of a start that was refused, on a host that no longer answers. The flow phase waits for its drives, so the
// removal has to end in that phase and not in the steps phase after it.
func TestShutdownEndsTheCleanupOfARefusedStart(t *testing.T) {
	t.Parallel()
	env := map[string]string{"XDG_STATE_HOME": t.TempDir(), "XDG_CONFIG_HOME": t.TempDir()}
	getenv := func(key string) string { return env[key] }
	repo, base := buildWiringRepo(t)
	path, err := store.Path(getenv)
	if err != nil {
		t.Fatalf("store path: %v", err)
	}
	st := openPaneStore(t, path)
	drive, callerGoes := context.WithCancel(t.Context())
	defer callerGoes()
	removing := make(chan struct{})
	opts := options{
		socket: filepath.Join(t.TempDir(), "orreryd.sock"),
		hostWrap: func(_ string, host hostexec.Host) hostexec.Host {
			return unansweredRemoval{Host: host, callerGoes: callerGoes, removing: removing}
		},
	}
	opts.fleet = controllerNodeFleet(t, st, buildWiringHost, opts, getenv)
	host, err := startSessions(
		t.Context(), opts, buildWiringHost, st, &recordingRouter{}, slog.New(slog.DiscardHandler), getenv)
	if err != nil {
		t.Fatalf("startSessions: %v", err)
	}
	started := make(chan error, 1)
	go func() {
		_, startErr := host.steps.Start(drive, enginehost.StepStart{
			Agent: "reviewer", Prompt: "look", Workspace: repo, Revision: base, ReadOnly: true,
			Schema: `{"type":"object","properties":{"status":{"type":"string"}},"required":["status"]}`,
		})
		started <- startErr
	}()
	select {
	case <-removing:
	case startErr := <-started:
		t.Fatalf("Start returned %v before it removed the worktree", startErr)
	}
	// The start stands for a drive of the flow: flowDone closes only once it has returned, as it does for the flow's own
	// drives, and stopping the flow does not wait for it.
	stopFlow := host.stopFlow
	var refused error
	host.stopFlow = func() {
		stopFlow()
		<-host.flowDone
		drives := make(chan struct{})
		host.flowDone = drives
		go func() {
			refused = <-started
			close(drives)
		}()
	}

	if err = host.stop(); err != nil {
		t.Fatalf("stop sessions: %v", err)
	}

	if !errors.Is(refused, context.Canceled) {
		t.Errorf("Start = %v, want the caller's cancellation it was refused for", refused)
	}
	open, err := st.OpenSteps(t.Context())
	if err != nil {
		t.Fatalf("open steps: %v", err)
	}
	if slices.ContainsFunc(open, func(row store.StepRow) bool { return row.Workspace == repo }) {
		t.Errorf("open steps = %+v, want none for a refused start", open)
	}
}

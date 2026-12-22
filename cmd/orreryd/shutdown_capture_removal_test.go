package main

import (
	"context"
	"log/slog"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

const (
	captureRemovalEpic    = "orrery-5a6b7c8/capture-removal"
	captureRemovalCapture = "synthetic-capture"
	// captureRemovalWaiter is the tag the waiter names its commit by, so that the host can tell its rev-parse apart.
	captureRemovalWaiter = "waiter"
)

// unansweredRetirement is a host that never answers the removal of a worktree: each returns only when its ctx ends.
// removing receives once a removal is asked for, and resolved once the waiter's commit is resolved, after which the
// waiter asks for its worktree.
type unansweredRetirement struct {
	hostexec.Host

	removing chan struct{}
	resolved chan struct{}
}

func (h unansweredRetirement) Git(ctx context.Context, call hostexec.GitCall) ([]byte, error) {
	switch {
	case len(call.Args) >= 2 && call.Args[0] == "worktree" && call.Args[1] == "remove":
		signalOnce(h.removing)
		<-ctx.Done()
		return nil, ctx.Err()
	case slices.Contains(call.Args, captureRemovalWaiter+"^{commit}"):
		defer signalOnce(h.resolved)
	}
	return h.Host.Git(ctx, call)
}

// signalOnce leaves one signal in ch, which holds one.
func signalOnce(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// TestShutdownEndsTheRetirementACaptureWorktreeWaitsOn checks that orreryd's shutdown returns while a capture's worktree
// is being removed on a host that no longer answers, and something the flow phase waits for wants another capture
// worktree. The removal holds the captures' turns, and the captures close only after the flow, the evidence and the
// gatherers, so the removal has to end before any of those is waited for. The capture's work stays open, so a restart
// retires its worktree.
func TestShutdownEndsTheRetirementACaptureWorktreeWaitsOn(t *testing.T) {
	t.Parallel()
	env := map[string]string{"XDG_STATE_HOME": t.TempDir(), "XDG_CONFIG_HOME": t.TempDir()}
	getenv := func(key string) string { return env[key] }
	repo, base := buildWiringRepo(t)
	buildWiringGit(t, repo, "commit", "-q", "--allow-empty", "-m", "waiter")
	buildWiringGit(t, repo, "tag", captureRemovalWaiter)
	path, err := store.Path(getenv)
	if err != nil {
		t.Fatalf("store path: %v", err)
	}
	st := openPaneStore(t, path)
	captureRemovalSeed(t, st, repo, base)
	removing, resolved := make(chan struct{}, 1), make(chan struct{}, 1)
	opts := options{
		socket: filepath.Join(t.TempDir(), "orreryd.sock"),
		hostWrap: func(_ string, host hostexec.Host) hostexec.Host {
			return unansweredRetirement{Host: host, removing: removing, resolved: resolved}
		},
	}
	opts.fleet = controllerNodeFleet(t, st, buildWiringHost, opts, getenv)
	host, err := startSessions(
		t.Context(), opts, buildWiringHost, st, &recordingRouter{}, slog.New(slog.DiscardHandler), getenv)
	if err != nil {
		t.Fatalf("startSessions: %v", err)
	}
	<-removing
	// The waiter stands for a drive of the flow: stopping the flow ends its ctx, and flowDone closes only once it has
	// returned.
	drive, endDrive := context.WithCancel(t.Context())
	defer endDrive()
	waited := make(chan struct{})
	go func() {
		defer close(waited)
		_, release, waitErr := host.gathererWorktree(drive, captureRemovalEpic, captureRemovalWaiter)
		if waitErr == nil {
			release()
		}
	}()
	<-resolved
	stopFlow := host.stopFlow
	host.stopFlow = func() {
		endDrive()
		stopFlow()
		<-host.flowDone
		host.flowDone = waited
	}

	if err = host.stop(); err != nil {
		t.Fatalf("stop sessions: %v", err)
	}

	left, err := st.UnrecordedCaptureEnds(t.Context())
	if err != nil {
		t.Fatalf("unrecorded capture ends: %v", err)
	}
	if !slices.ContainsFunc(left, func(c store.Capture) bool { return c.ID == captureRemovalCapture }) {
		t.Errorf(
			"captures left for a restart = %+v, want %s, whose worktree was not retired",
			left,
			captureRemovalCapture,
		)
	}
}

// captureRemovalSeed stores an epic over repo and a capture of it at base that ended, whose end is not yet recorded as
// the end of its work, so a start retires its worktree.
func captureRemovalSeed(t *testing.T, st *store.Store, repo, base string) {
	t.Helper()
	at := time.Unix(1_700_000_000, 0)
	if err := st.CreateEpic(t.Context(), store.ChangeRow{
		ID: captureRemovalEpic, Repository: repo, Base: base, Title: "Synthetic epic", Intent: "Synthetic intent.",
		Care: "serious", Phase: "accepted", Created: at, Changed: at,
	}); err != nil {
		t.Fatalf("create epic: %v", err)
	}
	if err := st.AddCapture(t.Context(), store.Capture{
		ID: captureRemovalCapture, Epic: captureRemovalEpic, Repository: repo, Step: "synthetic-step", Role: "step",
		Runner: "local", Commit: base, Argv: []string{"true"}, Limit: 60, Created: at,
	}); err != nil {
		t.Fatalf("add capture: %v", err)
	}
	if err := st.RecordCaptureEnd(t.Context(), captureRemovalCapture, store.EvidenceCapture{At: at}); err != nil {
		t.Fatalf("record capture end: %v", err)
	}
}

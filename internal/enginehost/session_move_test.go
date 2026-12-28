package enginehost

import (
	"bytes"
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"

	"github.com/joshsymonds/orrery/internal/cli"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestSessionMoveAtTurnBoundary(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	m, path := newTestManager(t, fakeClaudePath(t))
	m.files = hostexec.LocalHosts()
	dir := t.TempDir()
	id, err := m.Start(ctx, StartRequest{Dir: dir, Prompt: "READDONE"})
	if err != nil {
		t.Fatal(err)
	}
	pid := fakePID(t, dir)
	req := MoveRequest{ID: id, Host: "missing", Operation: "first", Model: "sonnet"}
	if _, err = m.Move(ctx, req); err == nil {
		t.Fatal("accepted unknown host")
	}
	req.Host = testHostName
	p, err := m.Move(ctx, req)
	if err != nil || p.Generation != 1 || p.Phase != "pending" {
		t.Fatalf("move %+v %v", p, err)
	}
	if deliveryErr := m.DeliverCron(
		ctx,
		DeliverRequest{ID: id, Text: "later", PromptID: "cron"},
	); !errors.Is(
		deliveryErr,
		ErrSessionBusy,
	) {
		t.Fatalf("cron should wait during move: %v", deliveryErr)
	}
	if err = m.Say(ctx, SayRequest{ID: id, Text: "after move", PromptID: "once"}); err != nil {
		t.Fatal(err)
	}
	if n := stdinLinesWith(t, dir, "after move"); n != 0 {
		t.Fatal("queued input delivered to old writer")
	}
	releaseHeldTurn(t, dir)
	gateWaitGone(t, pid)
	if err = m.reconcileMove(ctx, id); err != nil {
		t.Fatal(err)
	}
	waitHistory(
		t,
		engineOf(m),
		path,
		id,
		"replacement reply",
		func(h store.EngineHistory) bool { return turnEndCount(h) == 2 },
	)
	p, err = m.Move(ctx, req)
	if err != nil || p.Generation != 1 || p.Phase != "placed" || p.Desired.Model != "sonnet" {
		t.Fatalf("retry %+v %v", p, err)
	}
	starts := strings.Join(fakeStarts(t, dir), " ")
	if !strings.Contains(starts, "sonnet") || strings.Contains(starts, "--resume") ||
		!strings.Contains(starts, "session_history") {
		t.Fatalf("launch args %s", starts)
	}
	req.Operation = "stale"
	if _, err = m.Move(ctx, req); err == nil {
		t.Fatal("accepted stale generation")
	}
	if n := stdinLinesWith(t, dir, "after move"); n != 1 {
		t.Fatalf("replacement input count %d", n)
	}
}

func TestSessionMoveFleet(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	f := startNodeFleet(t, sh)
	db, path := openStore(t)
	writer := NewWriter(WriterConfig{Applier: db})
	startRun(t, writer)
	root := holderRoot(t)
	cfg := Config{
		Store:    db,
		Writer:   writer,
		HostName: f.Controller,
		Shell:    sh,
		Claude:   fakeClaudePath(t),
		Environ:  []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()},
		StateDir: root,
		Hosts:    map[string]holderhost.Host{"b": f.Holders["b"]},
		Files:    f.Hosts,
	}
	m := newHostedManager(t, cfg)
	t.Cleanup(m.Close)
	repo := stepGitTestRepo(t)
	stepGitTestWrite(t, repo, "Case/work", "dirty")
	dir := filepath.Join(repo, "Case")
	id, err := m.Start(ctx, StartRequest{Dir: dir, Prompt: "original"})
	if err != nil {
		t.Fatal(err)
	}
	pid := fakePID(t, dir)
	waitHistory(t, engineOf(m), path, id, "old reply", func(h store.EngineHistory) bool { return h.State == "done" })
	socket := filepath.Join(t.TempDir(), "daemon.sock")
	ln, err := Listen(protocol.SessionSocketPath(socket))
	if err != nil {
		t.Fatal(err)
	}
	serve, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		done <- ServeWith(serve, ln, ServeConfig{Commands: m, OwnerPeer: func(context.Context) bool { return true }})
	}()
	defer cancel()
	var out bytes.Buffer
	if err = cli.Session(
		ctx,
		socket,
		[]string{"move", id, "--host", "unknown"},
		&out,
		os.Getenv,
	); err == nil ||
		!strings.Contains(err.Error(), "unknown") {
		t.Fatalf("unknown host %v", err)
	}
	f.StopAgent(t, "b")
	f.WaitReach(t, "b", false)
	if err = cli.Session(
		ctx,
		socket,
		[]string{"move", id, "--host", "b", "--harness", "claude"},
		&out,
		os.Getenv,
	); err != nil {
		t.Fatal(err)
	}
	gateWaitGone(t, pid)
	if err = m.reconcileMove(ctx, id); err == nil || !strings.Contains(err.Error(), "unreachable") {
		t.Fatalf("offline destination %v", err)
	}
	out.Reset()
	if err = cli.Session(
		ctx,
		socket,
		[]string{"inspect", id},
		&out,
		os.Getenv,
	); err != nil ||
		!strings.Contains(out.String(), "unreachable") {
		t.Fatalf("inspect %v %s", err, out.String())
	}
	if err = m.Say(ctx, SayRequest{ID: id, Text: "followup"}); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	m.Close()
	f.RestartAgent(t, "b")
	f.WaitReach(t, "b", true)
	replacement := newHostedManager(t, cfg)
	t.Cleanup(replacement.Close)
	if err = replacement.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if !replacement.isMoving(id) {
		t.Fatal("lost pending operation")
	}
	moved := make(chan struct{}, 1)
	db.OnTurnEnded(func(session string) {
		if session == id {
			select {
			case moved <- struct{}{}:
			default:
			}
		}
	})
	defer db.OnTurnEnded(nil)
	run, stop := context.WithCancel(ctx)
	finished := make(chan struct{})
	go func() { defer close(finished); replacement.RunMoves(run) }()
	defer stop()
	select {
	case <-moved:
	case <-finished:
		t.Fatal("placement worker exited before replacement replied")
	}
	h := waitHistory(
		t,
		engineOf(replacement),
		path,
		id,
		"moved reply",
		func(h store.EngineHistory) bool { return turnEndCount(h) == 2 },
	)
	stop()
	<-finished
	if h.Host != "b" || filepath.Base(h.Dir) != "Case" || !strings.HasPrefix(h.Dir, f.Roots["b"]+"/") {
		t.Fatalf("moved to %s:%s", h.Host, h.Dir)
	}
	if b, e := os.ReadFile(filepath.Join(h.Dir, "work")); e != nil || string(b) != "dirty" {
		t.Fatalf("workspace %s %v", b, e)
	}
	requireEnviron(t, fakePID(t, h.Dir), protocol.EnvGeneration+"=1")
	checkDirectorPlacement(t, replacement, id, true)
	if replacement.admitAction(id, "0") {
		t.Fatal("accepted stale action")
	}
	if !replacement.admitAction(id, "1") {
		t.Fatal("denied current generation")
	}
	replacement.endAction(id)
	p, err := replacement.InspectPlacement(ctx, id)
	if err != nil || p.Revision != stepGitTestRun(t, repo, "rev-parse", "HEAD") || p.CheckpointGeneration != 1 ||
		p.Checkpoint.Dir == dir {
		t.Fatalf("checkpoint %+v %v", p, err)
	}
	stepGitTestWrite(t, h.Dir, "work", "later live edit")
	if b, e := os.ReadFile(filepath.Join(p.Checkpoint.Dir, "work")); e != nil || string(b) != "dirty" {
		t.Fatalf("checkpoint %s %v", b, e)
	}
	f.StopAgent(t, "b")
	f.WaitReach(t, "b", false)
	next, e := replacement.Move(
		ctx,
		MoveRequest{ID: id, Host: f.Controller, Operation: "after-loss", ExpectedGeneration: 1},
	)
	if e != nil || next.Reachable || next.Checkpoint != p.Checkpoint || next.CheckpointGeneration != 1 ||
		next.ActualGeneration != 1 ||
		next.Generation != 2 {
		t.Fatalf("loss status %+v %v", next, e)
	}
	if e = replacement.reconcileMove(ctx, id); e == nil {
		t.Fatal("moved from unreachable source")
	}
	f.RestartAgent(t, "b")
	f.WaitReach(t, "b", true)
	if _, e = replacement.Move(
		ctx,
		MoveRequest{ID: id, Host: "b", Operation: "back", ExpectedGeneration: 2},
	); e != nil {
		t.Fatal(e)
	}
	if e = replacement.reconcileMove(ctx, id); e != nil {
		t.Fatalf("recover remote source: %v", e)
	}
	restored, e := replacement.InspectPlacement(ctx, id)
	if e != nil || restored.Phase != movePlaced || restored.Checkpoint != p.Checkpoint ||
		restored.ActualGeneration != 3 {
		t.Fatalf("restored %+v %v", restored, e)
	}
}

func TestSessionMoveSupersede(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	m, path, _, _ := newHostsManager(t, fakeClaudePath(t))
	m.files = hostexec.LocalHosts()
	dir := t.TempDir()
	id, err := m.Start(ctx, StartRequest{Dir: dir, Prompt: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	pid := fakePID(t, dir)
	waitHistory(
		t,
		engineOf(m),
		path,
		id,
		"original reply",
		func(h store.EngineHistory) bool { return h.State == "done" },
	)
	row, err := m.engineRow(ctx, id)
	if err != nil || savedThread(row) == "" {
		t.Fatalf("source thread %v %v", row, err)
	}
	req := MoveRequest{ID: id, Host: "b", Operation: "blocked"}
	if _, err = m.Move(ctx, req); err != nil {
		t.Fatal(err)
	}
	gateWaitGone(t, pid)
	if err = m.reconcileMove(ctx, id); err == nil {
		t.Fatal("copied without authorized workspace")
	}
	if err = m.Say(ctx, SayRequest{ID: id, Text: "queued owner input"}); err != nil {
		t.Fatal(err)
	}
	req.Host, req.Operation, req.ExpectedGeneration = "a", "stay", 1
	if _, err = m.Move(ctx, req); err != nil {
		t.Fatal(err)
	}
	if err = m.reconcileMove(ctx, id); err != nil {
		t.Fatal(err)
	}
	h := waitHistory(
		t,
		engineOf(m),
		path,
		id,
		"native resume",
		func(h store.EngineHistory) bool { return turnEndCount(h) == 2 },
	)
	if h.Host != "a" || h.Dir != dir || stdinLinesWith(t, dir, "queued owner input") != 1 {
		t.Fatal("source or queue lost")
	}
	if args := strings.Join(
		fakeStarts(t, dir),
		" ",
	); !strings.Contains(args, "--resume") ||
		!strings.Contains(args, savedThread(row)) {
		t.Fatalf("lost native thread %s", args)
	}
}

func TestSessionMoveQuestion(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	m, path := newTestManager(t, fakeClaudePath(t))
	m.files = hostexec.LocalHosts()
	dir := t.TempDir()
	id, err := m.Start(ctx, StartRequest{Dir: dir, Prompt: "ASK"})
	if err != nil {
		t.Fatal(err)
	}
	h := waitHistory(
		t,
		engineOf(m),
		path,
		id,
		"question",
		func(h store.EngineHistory) bool { return h.State == "waiting" },
	)
	pid := fakePID(t, dir)
	if _, err = m.Move(
		ctx,
		MoveRequest{ID: id, Host: testHostName, Harness: "codex", Operation: "change"},
	); err != nil {
		t.Fatal(err)
	}
	if err = m.reconcileMove(ctx, id); err == nil {
		t.Fatal("abandoned question")
	}
	if err = m.Answer(ctx, id, requestIDOf(t, h), "red"); err != nil {
		t.Fatal(err)
	}
	gateWaitGone(t, pid)
	if err = m.reconcileMove(ctx, id); err != nil {
		t.Fatal(err)
	}
	p, err := m.InspectPlacement(ctx, id)
	if err != nil || p.Actual.Harness != "codex" || p.Phase != movePlaced || len(m.Live()) != 0 {
		t.Fatalf("idle replacement %+v %v", p, err)
	}
	if !hasBlock(t, historyOf(t, path, id), "fake answered 1") {
		t.Fatal("lost answer")
	}
}

func TestSessionMoveFence(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	m, path := newTestManager(t, fakeClaudePath(t))
	m.files = hostexec.LocalHosts()
	dir := t.TempDir()
	id, err := m.Start(ctx, StartRequest{Dir: dir, Prompt: "first"})
	if err != nil {
		t.Fatal(err)
	}
	pid := fakePID(t, dir)
	waitHistory(t, engineOf(m), path, id, "first turn", func(h store.EngineHistory) bool { return h.State == "done" })
	sock, _ := startServer(t, m)
	client := enginev1connect.NewSessionPlacementClient(unixHTTPClient(t, sock), cli.SessionBaseURL)
	_, err = client.Move(ctx, connect.NewRequest(&v1.MoveRequest{Id: id, Host: testHostName, Operation: "denied"}))
	if connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("unverified move %v", err)
	}
	if !m.admitAction(id, "") {
		t.Fatal("first action refused")
	}
	if _, err = m.Move(
		ctx,
		MoveRequest{ID: id, Host: testHostName, Operation: "replace", Model: "sonnet"},
	); err != nil {
		t.Fatal(err)
	}
	gateWaitGone(t, pid)
	if err = m.reconcileMove(ctx, id); err == nil {
		t.Fatal("replaced during admitted action")
	}
	m.endAction(id)
	if err = m.reconcileMove(ctx, id); err != nil {
		t.Fatal(err)
	}
	req := connect.NewRequest(&v1.SayRequest{Id: id, Text: "stale"})
	req.Header().Set(protocol.HeaderSession, id)
	if _, err = newClient(t, sock).Say(ctx, req); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("stale caller %v", err)
	}
	checkDirectorPlacement(t, m, id, false)
	if len(m.Live()) > 0 {
		t.Fatal("stale action started a holder")
	}
}

// The old holder must lose authority even when it knows the stable session ID.
// Only calls from the replacement should reach the Delivery handler.
func checkDirectorPlacement(t *testing.T, m *Manager, id string, relay bool) {
	t.Helper()
	handler := NewHandler
	if relay {
		handler = NewRelayHandler
	}
	srv := httptest.NewServer(
		handler(ServeConfig{Commands: m, Delivery: enginev1connect.UnimplementedDeliveryHandler{}}),
	)
	defer srv.Close()
	client := enginev1connect.NewDeliveryClient(srv.Client(), srv.URL)
	req := connect.NewRequest(&v1.ActRequest{DesignId: "design", Generation: 1})
	req.Header().Set(protocol.HeaderSession, id)
	for generation, want := range map[string]connect.Code{"0": connect.CodeFailedPrecondition, "1": connect.CodeUnimplemented} {
		req.Header().Set(protocol.HeaderGeneration, generation)
		if _, err := client.Act(t.Context(), req); connect.CodeOf(err) != want {
			t.Errorf("Director placement %s, want %v, got %v", generation, want, err)
		}
	}
}

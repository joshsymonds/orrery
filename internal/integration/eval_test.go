package integration_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/vada/internal/eval/native"
	"github.com/joshsymonds/vada/internal/protocol"
	"github.com/joshsymonds/vada/internal/waittest"
)

// TestNativeEval runs an ordinary writing step through the controller and node.
// A blocked return exercises the structured result without requiring a commit.
func TestNativeEval(t *testing.T) {
	p := newDeliveryProject(t)
	p.socket = filepath.Join(p.sessionDir(t, "vada-eval"), "vadad.sock")
	p.sessions = protocol.SessionSocketPath(p.socket)
	p.env = append(withoutEnv(p.env, "VADA_SOCKET"), "VADA_SOCKET="+p.socket)
	stepReadoptWrite(t, filepath.Join(p.root, "config", "vada", "role-definitions.toml"), `[eval-writer]
harness = "claude"
model = "example-model"
effort = "high"
`)

	worktree := filepath.Join(p.root, "home", "snapshot")
	p.git(t, "worktree", "add", "--detach", worktree, p.base)
	daemon := p.startVadad(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	caller := p.conversation(t, "Evaluate the example project")
	cfg := native.Config{Socket: p.sessions, Caller: caller.Session, Generation: 0, Host: testHost}
	if err := native.CheckCaller(t.Context(), cfg); err == nil {
		t.Fatal("accepted live caller")
	}
	caller.send(t, fields{"prose": "Reserved"})
	waittest.Until(
		t,
		nil,
		"the evaluation caller stops",
		func() bool { return p.vada(t, "session", "stop", caller.Session).code == 0 },
	)
	if err := native.CheckCaller(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	job := native.Job{
		Agent: "eval-writer", Harness: "claude", Model: "example-model", Effort: "high",
		Kind: "engineering", Workspace: worktree, Revision: p.base,
		OwnedPaths: []string{"list"}, Prompt: "List the example entries in the requested format.",
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	type runResult struct {
		result native.Result
		err    error
	}
	done := make(chan runResult, 1)
	go func() {
		result, err := native.Run(ctx, cfg, job)
		done <- runResult{result, err}
	}()

	guard, stop := waittest.Guard(t)
	defer stop()
	const summary = "The output format was omitted."
	var step deliveryPeer
	select {
	case conn := <-p.requests:
		defer conn.Close()
		step.out = json.NewEncoder(conn)
		if err := json.NewDecoder(conn).Decode(&step); err != nil {
			t.Fatal(err)
		}
		if step.Cwd != worktree || !strings.Contains(step.Prompt, job.Prompt) || step.Schema == nil {
			t.Fatalf("unexpected assignment: %+v", step)
		}
		step.finish(t, "blocked", summary)
	case got := <-done:
		t.Fatalf("native.Run ended before the step reached the peer: %+v, %v", got.result, got.err)
	case <-guard:
		t.Fatal("waiting for evaluation step")
	}
	select {
	case got := <-done:
		if got.err != nil || got.result.StepID != step.Session || got.result.Status != "blocked" ||
			got.result.Response.Summary != summary {
			t.Fatalf("native.Run = %+v, %v for step %s", got.result, got.err, step.Session)
		}
	case <-guard:
		t.Fatalf("waiting for native.Run to observe step %s ending", step.Session)
	}
}

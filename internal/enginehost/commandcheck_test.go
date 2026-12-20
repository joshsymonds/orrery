package enginehost

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

func checkFixture(t *testing.T) (*CommandRuns, store.StepAdd, string) {
	t.Helper()
	f := newProofFixture(t)
	scope := f.index.first
	dir := stepGitTestRepo(t)
	base := stepGitTestRun(t, dir, "rev-parse", "HEAD")
	tip := stepGitTestCommit(t, dir, map[string]string{"owned": "solution"})
	host := hostexec.NewLocal()
	slot := uint32(0)
	req := TaskProofRequest{
		Change:     scope.Change,
		Task:       "T2",
		Step:       "gate-writer",
		Gate:       "check",
		GateDigest: "reviewed",
		Stage:      TaskGate,
		Base:       base,
		Version:    3,
		Try:        2,
		Slot:       &slot,
	}
	start := StepStart{ID: req.Step, Task: req.Task, Epic: req.Change, Revision: base, ProofGate: &req}
	gate, err := new(Steps).resolveStepGate(t.Context(), "", host, start)
	if err != nil {
		t.Fatal(err)
	}
	row := store.StepAdd{
		ID:         req.Step,
		Task:       req.Task,
		Epic:       req.Change,
		Role:       "implementer",
		Agent:      "implementer",
		Agents:     `{"implementer":{"tools":["Bash"]}}`,
		Workspace:  scope.Repository,
		Worktree:   dir,
		Revision:   base,
		Owned:      []string{"owned"},
		GateName:   gate.name,
		GateSource: gate.source,
		Gate:       gate.argv,
	}
	if err = f.store.ApplyEngine(
		t.Context(),
		[]store.EngineOp{store.EngineAdd{ID: row.ID, Dir: row.Workspace, Kind: store.KindStep}, row},
		contractTestAt(),
	); err != nil {
		t.Fatal(err)
	}
	name, err := f.store.EpicHost(t.Context(), row.Epic)
	if err != nil {
		t.Fatal(err)
	}
	runs := NewCommandRuns(CommandRunsConfig{Store: f.store, Hosts: hostexec.Map{name: host}})
	return runs, row, tip
}

func reviewedStartRequest(row store.StepAdd, name, tip string) *connect.Request[v1.StartCommandRequest] {
	req := connect.NewRequest(&v1.StartCommandRequest{Run: &v1.RunCommandRequest{Dir: row.Worktree, Limit: 30,
		Argv: []string{"orrery", name, row.Epic, row.GateName, tip}}})
	req.Header().Set(protocol.HeaderSession, row.ID)
	return req
}

func TestCommandWriterGate(t *testing.T) {
	t.Parallel()
	c, row, tip := checkFixture(t)
	driver := new(returnedProof)
	c.cfg.TaskStages = func(context.Context) (ProofStages, error) { return NewProofStages(driver), nil }
	svc := commandService{runs: c}
	ctx := t.Context()
	if _, err := svc.StartCommand(ctx, reviewedStartRequest(row, "task-check", row.Revision)); err == nil {
		t.Fatal("accepted wrong HEAD")
	}
	start, err := svc.StartCommand(ctx, reviewedStartRequest(row, "task-check", tip))
	if err != nil {
		t.Fatal(err)
	}
	read := connect.NewRequest(&v1.ReadCommandRequest{Id: start.Msg.Id, Wait: true})
	read.Header().Set(protocol.HeaderSession, row.ID)
	result, err := svc.ReadCommand(ctx, read)
	if err != nil || result.Msg.State != commandExited || driver.spec.Round != 1 || driver.spec.Candidate != tip {
		t.Fatalf("early gate %v %v", result, err)
	}
	early := driver.key
	r := &stepRun{
		stepRunConfig: stepRunConfig{
			taskStages: NewProofStages(driver),
			id:         row.ID,
			task:       row.Task,
			epic:       row.Epic,
			start:      row.Revision,
			host:       hostexec.NewLocal(),
			dir:        row.Worktree,
			gateName:   row.GateName,
			gateSource: row.GateSource,
		},
	}
	if check := r.taskGateCheck(ctx, 1, tip); !check.OK || driver.key != early {
		t.Fatalf("return activation changed: %+v", check)
	}
	driver.missing = true
	if r.taskGateCheck(ctx, 1, tip).OK {
		t.Fatal("subscriber result bypassed final inspection")
	}
}

func TestCommandCompositionAccess(t *testing.T) {
	t.Parallel()
	c, row, tip := checkFixture(t)
	ctx := t.Context()
	svc := commandService{runs: c}
	a, err := proof.FreezeActivation(
		proof.ActivationSpec{
			Change:     row.Epic,
			Node:       "take_main",
			Candidate:  tip,
			Repository: row.Workspace,
			Actor:      "director",
			Authority:  "pin",
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	key := proof.StageKey{Stage: "take_main", Activation: a}
	b := proof.StageBinding{Stage: key.Stage, Checks: []proof.BoundCheck{{Name: row.GateName}}}
	finish := c.BeginCompositionCheck(key, b)
	req := reviewedStartRequest(row, "check", tip)
	dup := c.BeginCompositionCheck(key, b)
	if _, err = svc.StartCommand(ctx, req); err == nil {
		t.Fatal("ambiguous node")
	}
	dup(false)
	first, err := svc.StartCommand(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	second, err := svc.StartCommand(ctx, req)
	if err != nil || first.Msg.Id == second.Msg.Id {
		t.Fatal("independent subscriptions", err)
	}
	if err = c.stopCaller(ctx, row.ID, first.Msg.Id, "withdraw"); err != nil {
		t.Fatal(err)
	}
	finish(true)
	read := connect.NewRequest(&v1.ReadCommandRequest{Id: second.Msg.Id, Wait: true})
	read.Header().Set(protocol.HeaderSession, row.ID)
	result, err := svc.ReadCommand(ctx, read)
	if err != nil || result.Msg.State != commandExited {
		t.Fatalf("second subscriber: %v %v", result, err)
	}
	if _, err = svc.StartCommand(ctx, req); err == nil {
		t.Fatal("reused old result")
	}
	read.Header().Add(protocol.HeaderSession, row.ID)
	if _, err = svc.ReadCommand(ctx, read); err == nil {
		t.Fatal("ambiguous identity")
	}
	read.Header().Set(protocol.HeaderSession, row.ID)
	if err = c.cfg.Store.ApplyEngine(
		ctx,
		[]store.EngineOp{store.StepEnd{ID: row.ID, End: "done"}},
		time.Now(),
	); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.ReadCommand(ctx, read); err == nil {
		t.Fatal("ended writer retained access")
	}
}

func TestCommandCheckRestart(t *testing.T) {
	t.Parallel()
	f, _ := joinFixture(t)
	r := store.CommandRun{
		Caller:  commandStartStep,
		Host:    commandStartHost,
		Dir:     f.dir,
		Created: f.runs.now(),
		Limit:   time.Minute,
		Argv: []string{
			"orrery",
			"check",
			"change",
			"check",
			strings.Repeat("a", 40),
		},
		Run:   []string{"", "stage-v1-abc"},
		State: store.CommandQueued,
	}
	id, err := f.store.AddCommandRun(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	r.ID = id
	if err = f.runs.resumeRun(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	stored, err := f.store.CommandRunByID(t.Context(), id)
	if err != nil || stored.End.State != commandNotRun || f.calls.Load() != 0 {
		t.Fatal("unexpected replay", err, stored.End)
	}
}

func TestCommandCheckFreshness(t *testing.T) {
	t.Parallel()
	b := proof.StageBinding{Stage: TaskGate, Gate: "check"}
	if ShareableTaskGate(proof.RunAuthority{Independent: true}, proof.ActivationSpec{}, b) {
		t.Fatal("independent request joined")
	}
	b.Scope.Fresh = true
	if ShareableTaskGate(proof.RunAuthority{}, proof.ActivationSpec{}, b) {
		t.Fatal("fresh request joined")
	}
	b.Scope = proof.Scope{Always: true}
	if ShareableTaskGate(proof.RunAuthority{}, proof.ActivationSpec{}, b) {
		t.Fatal("always-run gate shared")
	}
}

func TestCommandCheckPhaseIsolation(t *testing.T) {
	t.Parallel()
	b := proof.StageBinding{Scope: proof.Scope{Phases: []string{"check"}}}
	obs := []proof.Obligation{{Scope: proof.Scope{Fresh: true, Phases: []string{"release"}}}}
	if !b.AllowsCheckObservers(obs) {
		t.Fatal("unrelated obligation blocked check")
	}
	obs[0].Scope.Phases = append(obs[0].Scope.Phases, "check")
	if b.AllowsCheckObservers(obs) {
		t.Fatal("required fresh observation was shareable")
	}
}

func TestEarlyWriterSeesProofFailure(t *testing.T) {
	c, row, tip := checkFixture(t)
	c.cfg.TaskStages = func(context.Context) (ProofStages, error) { return NewProofStages(&returnedProof{missing: true}), nil }
	svc := commandService{runs: c}
	start, err := svc.StartCommand(t.Context(), reviewedStartRequest(row, "task-check", tip))
	if err != nil {
		t.Fatal(err)
	}
	read := connect.NewRequest(&v1.ReadCommandRequest{Id: start.Msg.Id, Wait: true})
	read.Header().Set(protocol.HeaderSession, row.ID)
	result, err := svc.ReadCommand(t.Context(), read)
	if err != nil || result.Msg.State != commandNotRun || !strings.Contains(result.Msg.Reason, "missing regression") {
		t.Fatalf("lost early diagnosis: %v %v", result, err)
	}
}

func TestCheckKeepsNewestGateDiagnosis(t *testing.T) {
	f, argv := joinFixture(t)
	r := store.CommandRun{
		Caller: commandStartStep, Host: commandStartHost, Dir: f.dir, Argv: argv,
		Created: f.runs.now(), Limit: time.Minute, State: store.CommandQueued,
	}
	w := checkWait{key: "stage-v1-abc", wait: func(context.Context) (bool, error) {
		return false, errors.New("missing proof\n" + strings.Repeat("x", stepGateCheckTail) +
			"\nAuthorization: Bearer EXAMPLEBEARERTOKEN\nfile.go:3: unused name")
	}}
	id, err := f.runs.recordCheck(t.Context(), r, w)
	if err != nil {
		t.Fatal(err)
	}
	run, err := f.runs.waitCommand(t.Context(), id)
	if err != nil || run.End.State != commandNotRun || !strings.Contains(run.End.Reason, "missing proof") ||
		!strings.HasSuffix(
			run.End.Reason,
			"file.go:3: unused name",
		) || strings.Contains(run.End.Reason, "EXAMPLEBEARERTOKEN") {
		t.Fatalf("lost or unsafe final line: %.100q %v", run.End.Reason, err)
	}
}

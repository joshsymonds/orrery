package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	record "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/redact"
	"github.com/joshsymonds/orrery/internal/store"
)

var checkCommit = regexp.MustCompile("^[0-9a-f]{40}([0-9a-f]{24})?$")

func reviewedArgv(a []string) bool {
	return len(a) >= 2 && a[0] == "orrery" && (a[1] == "check" || a[1] == "task-check")
}

// A subscription stores the stage digest in place of executable argv.
// An empty program can never run, including on a downgrade.
func reviewedRow(r store.CommandRun) bool {
	return len(r.Run) == 2 && r.Run[0] == "" && strings.HasPrefix(r.Run[1], "stage-v1-") && reviewedArgv(r.Argv)
}

type liveCheck struct {
	spec    proof.ActivationSpec
	binding proof.StageBinding
	key     string
	done    chan struct{}
	passed  bool
}

type checkWait struct {
	key  string
	wait func(context.Context) (bool, error)
}

// BeginCompositionCheck exposes only the current provisional node to observers.
// The interpreter decides the outcome. Withdrawal never touches a proof consumer.
func (c *CommandRuns) BeginCompositionCheck(key proof.StageKey, b proof.StageBinding) func(bool) {
	var spec proof.ActivationSpec
	if (key.Stage != "take_main" && key.Stage != "integrate") || key.Stage != b.Stage || key.Gate != "" ||
		b.Gate != "" {
		return func(bool) {}
	}
	if !b.AllowsCheckObservers(nil) ||
		len(b.Checks) == 0 ||
		json.Unmarshal([]byte(key.Activation.Identity()), &spec) != nil ||
		len(spec.Overlay) != 0 ||
		spec.Node == "" {
		return func(bool) {}
	}
	live := &liveCheck{spec: spec, binding: b, key: key.Key(), done: make(chan struct{})}
	c.mu.Lock()
	if c.checks == nil {
		c.checks = make(map[*liveCheck]struct{})
	}
	c.checks[live] = struct{}{}
	c.mu.Unlock()
	return func(passed bool) {
		c.mu.Lock()
		defer c.mu.Unlock()
		if _, open := c.checks[live]; open {
			delete(c.checks, live)
			live.passed = passed
			close(live.done)
		}
	}
}

func (c *CommandRuns) compositionWait(change, gate, commit, repo string) (checkWait, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var found *liveCheck
	for live := range c.checks {
		s := live.spec
		if s.Change != change || s.Repository != repo || s.Candidate != commit ||
			!slices.ContainsFunc(live.binding.Checks, func(b proof.BoundCheck) bool { return b.Name == gate }) {
			continue
		}
		if found != nil {
			return checkWait{}, proof.ErrStale
		}
		found = live
	}
	if found == nil {
		return checkWait{}, proof.ErrUnavailable
	}
	return checkWait{key: found.key, wait: func(ctx context.Context) (bool, error) {
		select {
		case <-ctx.Done():
			return false, nil
		case <-found.done:
			return found.passed, nil
		}
	}}, nil
}

// ShareableTaskGate excludes independent invocations even at the same commit.
func ShareableTaskGate(a proof.RunAuthority, s proof.ActivationSpec, b proof.StageBinding) bool {
	return b.Stage == TaskGate && !a.Fresh && !a.Independent && a.FreshnessID == "" &&
		b.AllowsCheckObservers(nil) && len(s.Overlay) == 0
}

func writerRequest(
	ctx context.Context,
	host hostexec.Host,
	row store.StepRow,
	r store.CommandRun,
) (TaskProofRequest, error) {
	req, valid := reviewedTaskGate(row.GateSource, row.ID, row.Task, row.Epic, row.GateName, row.Revision)
	a := r.Argv
	if row.End != "" || row.ReadOnly || row.LoopHeld || row.LoopStage != store.StepStageTurn ||
		row.Host != r.Host || row.Worktree != r.Dir || row.ID != r.Caller || row.Epic != a[2] || row.GateName != a[3] || !valid {
		return req, proof.ErrForbidden
	}
	checks := commitChecksWithoutOwned(ctx, host, r.Dir, row.Revision, a[4])
	if !row.Unowned {
		checks = append(checks, stepGitOwnedCheck(ctx, host, r.Dir, row.Revision, a[4], row.Owned, nil))
	}
	for _, check := range checks {
		if !check.OK {
			return req, fmt.Errorf("%s: %w", check.Name, proof.ErrStale)
		}
	}
	req.Candidate, req.Round = a[4], int64(row.LoopRound)+1
	return req, nil
}

func (c *CommandRuns) writerWait(
	ctx context.Context,
	host hostexec.Host,
	row store.StepRow,
	r store.CommandRun,
) (checkWait, error) {
	if c.cfg.TaskStages == nil || row.ID == "" {
		return checkWait{}, proof.ErrForbidden
	}
	req, err := writerRequest(ctx, host, row, r)
	if err != nil {
		return checkWait{}, err
	}
	stages, err := c.cfg.TaskStages(ctx)
	if err != nil {
		return checkWait{}, fmt.Errorf("load writer proof: %w", err)
	}
	plan, err := stages.TaskPlan(ctx, req)
	if err != nil {
		return checkWait{}, err
	}
	if plan.Unbound || plan.Exclusive || !ShareableTaskGate(plan.Authority, plan.Spec, plan.Binding) {
		return checkWait{}, proof.ErrUnavailable
	}
	key, err := req.WriterGateKey(plan)
	if err != nil {
		return checkWait{}, err
	}
	return checkWait{key: key.Key(), wait: func(waitCtx context.Context) (bool, error) {
		got, gateErr := stages.RequireTaskProof(waitCtx, req, plan)
		return gateErr == nil && got == key.Key(), gateErr
	}}, nil
}

func (c *CommandRuns) authorizedCheck(ctx context.Context, h http.Header, r store.CommandRun) bool {
	if len(r.Argv) != 5 || r.Repository == "" {
		return false
	}
	svc := proofService{store: c.cfg.Store}
	access, err := svc.access(ctx, h)
	scope := &record.ProofRecord_Scope{Change: r.Argv[2], Repository: r.Repository}
	return err == nil && access.Principal.Kind == contractBySession && access.Principal.ID == r.Caller &&
		svc.AuthorizeProofScope(ctx, access.Principal, scope) == nil
}

func validCheckRequest(req *v1.RunCommandRequest) bool {
	a := req.GetArgv()
	return req.GetLimit() > 0 && len(a) == 5 && a[2] != "" && a[3] != "" && checkCommit.MatchString(a[4]) &&
		req.GetEstimate() == nil &&
		filepath.IsAbs(req.GetDir())
}

func (c *CommandRuns) startCheck(
	ctx context.Context,
	h http.Header,
	req *v1.RunCommandRequest,
	notify bool,
) (*v1.RunCommandResponse, error) {
	a := req.GetArgv()
	if !validCheckRequest(req) {
		return nil, fmt.Errorf(
			"%w: use orrery check or orrery task-check with Change, gate and full commit, without an estimate",
			ErrCommandRefused,
		)
	}
	caller := h.Get(protocol.HeaderSession)
	name, host, err := c.callerHost(ctx, caller)
	if err != nil {
		return nil, err
	}
	if dirErr := requireDirOn(ctx, name, host, req.GetDir()); dirErr != nil {
		return nil, dirErr
	}
	r := store.CommandRun{Caller: caller, Host: name, Dir: req.GetDir(), Argv: slices.Clone(a), Notify: notify,
		Created: c.now(), Limit: time.Duration(req.GetLimit()) * time.Second, State: store.CommandQueued}
	epic, err := c.cfg.Store.Epic(ctx, a[2])
	r.Repository = epic.Repository
	if err != nil || !c.authorizedCheck(ctx, h, r) || (epic.ProofPin != nil && epic.ProofPin.Overrides != nil) {
		return nil, fmt.Errorf("%w: reviewed check unavailable to session", ErrCommandRefused)
	}
	w, err := c.resolveCheck(ctx, host, r)
	if err != nil {
		return nil, fmt.Errorf("%w: no matching reviewed %s for %s at %s: %w", ErrCommandRefused, a[1], a[3], a[4], err)
	}
	id, err := c.recordCheck(ctx, r, w)
	if err != nil {
		return nil, err
	}
	return &v1.RunCommandResponse{Id: commandRunID(id)}, nil
}

func (c *CommandRuns) resolveCheck(ctx context.Context, host hostexec.Host, r store.CommandRun) (checkWait, error) {
	a := r.Argv
	row, err := c.cfg.Store.Step(ctx, r.Caller)
	if err == nil && !c.commandAllowed(row) {
		return checkWait{}, proof.ErrForbidden
	}
	if err != nil && !errors.Is(err, store.ErrNoStep) {
		return checkWait{}, fmt.Errorf("resolve check session: %w", err)
	}
	if a[1] == "task-check" {
		return c.writerWait(ctx, host, row, r)
	}
	return c.compositionWait(a[2], a[3], a[4], r.Repository)
}

func (c *CommandRuns) recordCheck(ctx context.Context, r store.CommandRun, w checkWait) (int64, error) {
	r.Run = []string{"", w.key}
	id, err := c.cfg.Store.AddCommandRun(ctx, r)
	if err != nil {
		return 0, fmt.Errorf("record check: %w", err)
	}
	r.ID = id
	bg := context.WithoutCancel(ctx)
	go func() {
		settleErr := c.settle(bg, r, func(runCtx context.Context) (store.CommandEnd, bool) {
			waitCtx, cancel := context.WithTimeout(runCtx, r.Limit)
			defer cancel()
			passed, cause := w.wait(waitCtx)
			end := checkEnd(waitCtx, passed, w.key)
			if end.State == commandNotRun && cause != nil {
				end.Reason += ": " + stepJudgeTail(redact.Text(cause.Error()))
			}
			return end, false
		})
		if settleErr != nil {
			c.cfg.Logger.ErrorContext(bg, "settle check", "id", id, "err", settleErr)
		}
	}()
	return id, nil
}

func checkEnd(ctx context.Context, passed bool, key string) store.CommandEnd {
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return store.CommandEnd{State: commandLimit, Exit: -1, Reason: "check wait expired"}
	case ctx.Err() != nil:
		return store.CommandEnd{State: commandStopped, Exit: -1, Reason: "check subscription withdrawn"}
	case !passed:
		return store.CommandEnd{State: commandNotRun, Exit: -1, Reason: "gate not confirmed for " + key}
	default:
		return store.CommandEnd{State: commandExited, Stdout: []byte("gate confirmed for " + key + "\n")}
	}
}

// WriterGateKey identifies the exact activation an early command subscribes to.
func (req TaskProofRequest) WriterGateKey(plan *TaskProofPlan) (proof.StageKey, error) {
	if req.Stage != TaskGate || plan == nil || plan.Unbound {
		return proof.StageKey{}, proof.ErrInvalid
	}
	spec, err := req.activation(plan.Spec)
	if err != nil {
		return proof.StageKey{}, err
	}
	activation, err := proof.FreezeActivation(spec)
	if err != nil {
		return proof.StageKey{}, fmt.Errorf("freeze writer check: %w", err)
	}
	key := proof.StageKey{Activation: activation, Stage: TaskGate, Gate: req.Gate}
	return key, nil
}

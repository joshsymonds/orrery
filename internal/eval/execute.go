package eval

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/joshsymonds/vada/internal/eval/campaign"
	"github.com/joshsymonds/vada/internal/eval/native"
	"github.com/joshsymonds/vada/internal/eval/snapshot"
	"github.com/joshsymonds/vada/internal/ledger"
)

func (s study) validatePaths() error {
	c := s.cfg
	if !filepath.IsAbs(c.Socket) || c.Caller == "" || !filepath.IsAbs(c.Trees) || c.Generation < 0 ||
		c.Ledger != "" && !filepath.IsAbs(c.Ledger) {
		return errors.New("configure isolated controller Socket, Caller, placement and absolute Trees and ledger paths")
	}
	root, err := filepath.EvalSymlinks(c.Trees)
	if err != nil || root != c.Trees {
		return errors.New("directory Trees must exist and be canonical")
	}
	abs, err := filepath.EvalSymlinks(filepath.Dir(s.run.Dir))
	if err != nil || abs != filepath.Dir(s.run.Dir) || filepath.Clean(s.run.Dir) != s.run.Dir {
		return errors.New("use canonical --dir under an existing parent")
	}
	for _, p := range append([]string{s.run.Dir, c.Socket, c.Ledger, c.ControllerConfig}, c.Corpus...) {
		if p == root || strings.HasPrefix(p, root+"/") {
			return errors.New("keep private inputs and results outside Trees")
		}
	}
	return nil
}

func (s study) start(ctx context.Context, resume bool) error {
	if pathErr := s.validatePaths(); pathErr != nil {
		return pathErr
	}
	policy, policyErr := s.cfg.policy()
	if policyErr != nil {
		return policyErr
	}
	s.run.Policy = policy
	if err := s.ready(ctx); err != nil {
		return err
	}
	return errors.Join(s.run.Execute(ctx, resume, func(ctx context.Context, r campaign.Request) campaign.Worker {
		return s.worker(ctx, r, func(ctx context.Context, cfg native.Config, job native.Job) (native.Result, error) {
			if err := s.ready(ctx); err != nil {
				return native.Result{Status: infrastructure}, err
			}
			return native.Run(ctx, cfg, job)
		})
	}))
}

type launch func(context.Context, native.Config, native.Job) (native.Result, error)

func (s study) worker(ctx context.Context, r campaign.Request, start launch) campaign.Worker {
	p := s.run.Plans[r.TrialIndex]
	in := s.data.Cases[p.Index].Input
	trial := p.Trial
	cfg := s.controller()
	// A replay may reuse a result path after the previous run was archived.
	// Bind the retained snapshot to this launch, not the path of the campaign.
	name := fmt.Sprintf("%s-%06d-%d", uuid.NewString(), r.TrialIndex+1, r.WorkerIndex+1)
	tree, err := snapshot.Prepare(ctx, s.cfg.Repos[in.Repo], in.Revision, filepath.Join(s.cfg.Trees, name))
	if err != nil {
		return campaign.Worker{Status: infrastructure, Error: err.Error()}
	}
	job := native.Job{Agent: p.Agent, Model: trial.Model, Harness: trial.Harness, Effort: trial.Effort,
		Workspace: tree.Workspace, Revision: tree.Revision, Kind: in.Kind, Prompt: r.Prompt, Axes: r.Axes}
	if job.Kind == engineering {
		job.OwnedPaths = s.cfg.OwnedPaths[in.Repo]
	}
	result, err := start(ctx, cfg, job)
	w := campaign.Worker{
		Workspace:     tree.Workspace,
		Revision:      tree.Revision,
		StepID:        result.StepID,
		End:           result.End,
		Reason:        result.Reason,
		ResolvedModel: result.ResolvedModel,
		Rounds:        result.Rounds,
		Checks:        result.Checks,
		Uncertain:     result.Uncertain,
		Status:        result.Status,
		Response:      result.Response,
		RoutedUSD:     result.RoutedUSD,
		ListUSD:       result.ListUSD,
	}
	if err == nil && w.Status == complete && job.Kind == engineering {
		w.Response.Patch, err = tree.Patch(ctx)
	}
	if err != nil {
		w.Status = infrastructure
		w.Error = err.Error()
	}
	if w.StepID != "" && s.cfg.Ledger != "" {
		s.account(ctx, &w)
	}
	return w
}

func (s study) account(parent context.Context, w *campaign.Worker) {
	const limit = 5 * time.Second
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), limit)
	defer cancel()
	usage, err := ledger.NewReader(s.cfg.Ledger).Evaluation(ctx, w.StepID)
	if err != nil {
		w.Error = strings.TrimSpace(w.Error + " usage unavailable: " + err.Error())
		return
	}
	w.TokensMissing = usage.TokensMissing
	w.Requests, w.InputTokens, w.OutputTokens = usage.Requests, usage.InputTokens, usage.OutputTokens
	w.CacheReadTokens, w.CacheWriteTokens = usage.CacheReadTokens, usage.CacheWriteTokens
	w.RoutedUSD, w.ListUSD = usage.RoutedUSD, usage.ListUSD
}

func (s study) controller() native.Config {
	return native.Config{Socket: s.cfg.Socket, Host: s.cfg.Host, Caller: s.cfg.Caller, Generation: s.cfg.Generation}
}

func (s study) ready(parent context.Context) error {
	policy, err := s.cfg.policy()
	if err != nil || policy != s.run.Policy {
		return errors.New("controller policy changed")
	}
	const limit = 10 * time.Second
	ctx, cancel := context.WithTimeout(parent, limit)
	defer cancel()
	return errors.Join(native.CheckCaller(ctx, s.controller()))
}

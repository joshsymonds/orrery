// Package native runs one evaluation job through a private Vada controller.
package native

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/vada/internal/eval/bench"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	rpc "github.com/joshsymonds/vada/internal/gen/vada/engine/v1/enginev1connect"
	"github.com/joshsymonds/vada/internal/protocol"
)

// Config identifies the isolated controller, caller placement and execution host.
// Socket must be a canonical absolute path ending in vada-eval/sessions.sock.
// The directory and socket must be private to the current user. Generation
// zero is sent explicitly for a caller still at its initial placement.
type Config struct {
	Socket, Caller, Host string
	Generation           int64
}

// Job holds a candidate-visible assignment and the expected provider selection.
// Engineering requires a linked worktree and OwnedPaths. Discovery requires
// Axes and uses the controller's read-only checkout. Revision is the full
// snapshot HEAD ID on the selected host.
type Job struct {
	Agent, Model, Harness, Effort, Workspace, Revision, Kind, Prompt string
	Axes, OwnedPaths                                                 []string
}

// Result retains the last observed step and its check history even on failure.
// Rounds is the highest check round observed. Uncertain means a started step
// may still be running and the campaign should stop.
type Result struct {
	StepID, Status             string
	End, Reason, ResolvedModel string
	Rounds                     int
	Checks                     json.RawMessage
	Uncertain                  bool
	Response                   bench.Response
	RoutedUSD, ListUSD         *float64
}

const (
	baseURL        = "http://vadad.invalid"
	cleanupTimeout = 5 * time.Second
)

// Run starts one ordinary step. The caller supplies the deadline and a prepared,
// isolated workspace at the synthetic snapshot commit. Completed, blocked and harness-failure
// returns have nil errors. Costs and committed diffs are collected separately.
func Run(ctx context.Context, cfg Config, job Job) (Result, error) {
	result := Result{Status: "infrastructure"}
	if err := validate(cfg, job); err != nil {
		return result, err
	}
	client := &http.Client{
		Transport:     &http.Transport{DialContext: cfg.dial},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	defer client.CloseIdleConnections()
	r := runner{cfg: cfg, job: job, steps: rpc.NewStepsClient(client, baseURL)}
	err := r.execute(ctx, rpc.NewChangesClient(client, baseURL), &result)
	if err != nil && ctx.Err() != nil {
		err = errors.Join(ctx.Err(), err)
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			result.Status = "timeout"
		}
	}
	return result, err
}

type runner struct {
	cfg   Config
	job   Job
	steps rpc.StepsClient
}

func request[T any](cfg Config, msg *T) *connect.Request[T] {
	req := connect.NewRequest(msg)
	req.Header().Set(protocol.HeaderSession, cfg.Caller)
	req.Header().Set(protocol.HeaderGeneration, strconv.FormatInt(cfg.Generation, 10))
	return req
}

func (r runner) execute(ctx context.Context, changes rpc.ChangesClient, result *Result) error {
	if err := r.checkSelection(ctx); err != nil {
		return err
	}
	feed, err := changes.Watch(ctx, request(r.cfg, &v1.ChangesWatchRequest{}))
	if err != nil {
		return fmt.Errorf("watch changes: %w", err)
	}
	step, err := r.dispatch(ctx, feed, result)
	if step != nil {
		err = errors.Join(err, result.observe(step))
	}
	if err != nil && result.StepID != "" && result.End == "" {
		err = errors.Join(err, r.stop(ctx, result))
	}
	if stepErr := errors.Join(err, feed.Close()); stepErr != nil {
		return stepErr
	}
	// Recheck the catalog after the terminal row. For named roles this
	// also checks effort, which StepStatus does not expose.
	if selectionErr := r.checkSelection(ctx); selectionErr != nil {
		return selectionErr
	}
	return answer(step, r.job.Kind, result)
}

func (r runner) dispatch(ctx context.Context, feed *changeStream, result *Result) (*v1.Step, error) {
	if !feed.Receive() {
		return nil, streamError(feed)
	}
	if !feed.Msg().Opened {
		return nil, errors.New("missing change subscription acknowledgement")
	}

	start, err := r.job.start(r.cfg.Host)
	if err != nil {
		return nil, err
	}
	resp, err := r.steps.StartStep(ctx, request(r.cfg, start))
	if err != nil {
		err = fmt.Errorf("start evaluation step: %w", err)
		if startRefused(err) {
			return nil, err
		}
	} else if !ordinary(resp.Msg.Id) || resp.Msg.Id == r.cfg.Caller {
		err = errors.New("invalid evaluation step ID")
	}
	if err != nil {
		match, lookupErr := r.reconcile(ctx)
		if lookupErr != nil {
			result.Uncertain = true
			return nil, errors.Join(err, lookupErr)
		}
		result.StepID = match.Id
		return match, err
	}
	result.StepID = resp.Msg.Id
	return r.wait(ctx, feed, result.StepID)
}

// Only a refusal from the controller establishes that no work was admitted.
func startRefused(err error) bool {
	switch connect.CodeOf(err) {
	case connect.CodeInvalidArgument, connect.CodeFailedPrecondition, connect.CodePermissionDenied:
		return connect.IsWireError(err)
	default:
		return false
	}
}

func (r runner) checkSelection(ctx context.Context) error {
	resp, err := r.steps.ListStepModels(ctx, request(r.cfg, &v1.ListStepModelsRequest{}))
	if err != nil {
		return fmt.Errorf("list evaluation models: %w", err)
	}
	j := r.job
	if j.Agent == "" {
		if !slices.Contains(resp.Msg.CodexModels, j.Model) {
			return fmt.Errorf("explicit Codex model %q unavailable", j.Model)
		}
		return nil
	}
	found := false
	for _, a := range resp.Msg.Agents {
		if a.Agent != j.Agent {
			continue
		}
		if found || a.Harness != j.Harness || a.Model != j.Model || a.Effort != j.Effort {
			return fmt.Errorf("registration for %q does not uniquely match harness, model and effort", j.Agent)
		}
		found = true
	}
	if !found || resp.Msg.AgentsUnavailable != "" {
		return fmt.Errorf("evaluation agent %q unavailable", j.Agent)
	}
	return nil
}

type changeStream = connect.ServerStreamForClient[v1.ChangesWatchResponse]

func streamError(feed *changeStream) error {
	if err := feed.Err(); err != nil {
		return fmt.Errorf("receive step changes: %w", err)
	}
	return errors.New("change stream ended prematurely")
}

// Keep the last identified row even if a later read fails.
func (r runner) wait(ctx context.Context, feed *changeStream, id string) (*v1.Step, error) {
	var last *v1.Step
	for feed.Receive() {
		// Vada publishes called-step writes under the caller, including the
		// terminal write. Siblings can wake us too.
		if !slices.Contains(feed.Msg().Sessions, r.cfg.Caller) {
			continue
		}
		resp, err := r.steps.StepStatus(ctx, request(r.cfg, &v1.StepStatusRequest{Id: id}))
		if err != nil {
			return last, fmt.Errorf("read evaluation step: %w", err)
		}
		s := resp.Msg.Step
		if !r.matchesJob(s) || s.Id != id {
			return last, errors.New("step identity or workspace differs from requested job")
		}
		if !r.job.matchesSelection(s) {
			return s, errors.New("step selection differs from requested job")
		}
		if s.End != "" {
			return s, nil
		}
		last = s
	}
	return last, streamError(feed)
}

func (r runner) matchesJob(s *v1.Step) bool {
	j := r.job
	agent := j.Agent
	if agent == "" {
		// enginehost.stepAssignment stores an inline role for explicit starts.
		agent = "vada-" + j.Harness
	}
	return s != nil && s.Caller == r.cfg.Caller && s.Host == r.cfg.Host && s.Workspace == j.Workspace &&
		s.Revision == j.Revision && s.ReadOnly == (j.Kind == discovery) && s.Agent == agent
}

func (j Job) matchesSelection(s *v1.Step) bool {
	// Antigravity can report the registered base ID before selecting the effort tier.
	if s.Harness != j.Harness {
		return false
	}
	suffix := "-" + j.Effort
	return s.Model == j.Model ||
		(j.Harness == "antigravity" && !strings.HasSuffix(j.Model, suffix) && s.Model == j.Model+suffix)
}

// A lost response can leave a paid step running. Never repeat StartStep.
// The caller assigns a fresh workspace per job. A single listing cannot
// rule out a late start, so require exactly one matching row.
func (r runner) reconcile(ctx context.Context) (*v1.Step, error) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	resp, err := r.steps.ListSteps(cleanup, request(r.cfg, &v1.ListStepsRequest{}))
	if err != nil {
		return nil, fmt.Errorf("reconcile evaluation start: %w", err)
	}
	var match *v1.Step
	for _, s := range resp.Msg.Steps {
		if !r.matchesJob(s) || !r.job.matchesSelection(s) {
			continue
		}
		if match != nil {
			return nil, errors.New("multiple matching evaluation steps after start")
		}
		match = s
	}
	if match == nil || !ordinary(match.Id) || match.Id == r.cfg.Caller {
		return nil, errors.New("no identifiable evaluation step after start")
	}
	return match, nil
}

func (r runner) stop(ctx context.Context, result *Result) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	if _, err := r.steps.StopStep(cleanup, request(r.cfg, &v1.StopStepRequest{Id: result.StepID})); err != nil {
		result.Uncertain = true
		return fmt.Errorf("stop evaluation step: %w", err)
	}
	return nil
}

// Each row carries all rounds. Keep failed checks explicit in the JSON even
// when the protobuf's zero value for ok would otherwise be omitted.
func (result *Result) observe(step *v1.Step) error {
	result.End, result.Reason, result.ResolvedModel = step.End, step.Reason, step.Model
	type check struct {
		Round  uint32 `json:"round"`
		Name   string `json:"name"`
		OK     bool   `json:"ok"`
		Detail string `json:"detail"`
	}
	checks := make([]check, len(step.Checks))
	for i, c := range step.Checks {
		result.Rounds = max(result.Rounds, int(c.Round))
		checks[i] = check{c.Round, c.Name, c.Ok, c.Detail}
	}
	history, err := json.Marshal(checks)
	if err != nil {
		return fmt.Errorf("encode evaluation checks: %w", err)
	}
	result.Checks = history
	return nil
}

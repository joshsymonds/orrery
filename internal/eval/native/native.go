// Package native runs one evaluation job through a private Vada controller.
package native

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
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

// Job holds a candidate-visible assignment and the expected registered selection.
// Engineering requires a linked worktree and OwnedPaths. Discovery requires
// Axes and uses the controller's read-only checkout. Revision is the full
// snapshot HEAD ID on the selected host.
type Job struct {
	Agent, Model, Harness, Effort, Workspace, Revision, Kind, Prompt string
	Axes, OwnedPaths                                                 []string
}

// Result carries the step identity even when observing it failed.
type Result struct {
	StepID, Status     string
	Response           bench.Response
	RoutedUSD, ListUSD *float64
}

const (
	baseURL     = "http://vadad.invalid"
	stopTimeout = 5 * time.Second
)

// Run starts one ordinary step. The caller supplies the deadline and a prepared,
// isolated workspace at the synthetic snapshot commit. Complete and blocked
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
	if err := r.checkAgent(ctx); err != nil {
		return err
	}
	feed, err := changes.Watch(ctx, request(r.cfg, &v1.ChangesWatchRequest{}))
	if err != nil {
		return fmt.Errorf("watch changes: %w", err)
	}
	id, step, err := r.dispatch(ctx, feed)
	result.StepID = id
	if stepErr := errors.Join(err, feed.Close()); stepErr != nil {
		return stepErr
	}
	// StepStatus has no effort field. Reject changes to the registration
	// between preflight and the terminal row.
	if agentErr := r.checkAgent(ctx); agentErr != nil {
		return agentErr
	}
	return answer(step, r.job.Kind, result)
}

func (r runner) dispatch(ctx context.Context, feed *changeStream) (string, *v1.Step, error) {
	if !feed.Receive() {
		return "", nil, streamError(feed)
	}
	if !feed.Msg().Opened {
		return "", nil, errors.New("missing change subscription acknowledgement")
	}

	start, err := r.job.start(r.cfg.Host)
	if err != nil {
		return "", nil, err
	}
	resp, err := r.steps.StartStep(ctx, request(r.cfg, start))
	if err != nil {
		return "", nil, fmt.Errorf("start evaluation step: %w", err)
	}
	id := resp.Msg.Id
	if !ordinary(id) || id == r.cfg.Caller {
		return "", nil, errors.New("invalid evaluation step ID")
	}
	step, err := r.wait(ctx, feed, id)
	if err != nil {
		return id, nil, errors.Join(err, r.stop(ctx, id))
	}
	return id, step, nil
}

func (r runner) checkAgent(ctx context.Context) error {
	resp, err := r.steps.ListStepModels(ctx, request(r.cfg, &v1.ListStepModelsRequest{}))
	if err != nil {
		return fmt.Errorf("list evaluation agents: %w", err)
	}
	j := r.job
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

func (r runner) wait(ctx context.Context, feed *changeStream, id string) (*v1.Step, error) {
	for feed.Receive() {
		// Vada publishes called-step writes under the caller, including the
		// terminal write. Siblings can wake us too.
		if !slices.Contains(feed.Msg().Sessions, r.cfg.Caller) {
			continue
		}
		resp, err := r.steps.StepStatus(ctx, request(r.cfg, &v1.StepStatusRequest{Id: id}))
		if err != nil {
			return nil, fmt.Errorf("read evaluation step: %w", err)
		}
		s, j := resp.Msg.Step, r.job
		if s == nil || s.Id != id || s.Caller != r.cfg.Caller || s.Host != r.cfg.Host || s.Workspace != j.Workspace ||
			s.Revision != j.Revision || s.ReadOnly != (j.Kind == discovery) || s.Agent != j.Agent ||
			s.Harness != j.Harness || s.Model != j.Model {
			return nil, errors.New("step identity, workspace or selection differs from requested job")
		}
		if s.End != "" {
			return s, nil
		}
	}
	return nil, streamError(feed)
}

func (r runner) stop(ctx context.Context, id string) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopTimeout)
	defer cancel()
	if _, err := r.steps.StopStep(cleanup, request(r.cfg, &v1.StopStepRequest{Id: id})); err != nil {
		return fmt.Errorf("stop evaluation step: %w", err)
	}
	return nil
}

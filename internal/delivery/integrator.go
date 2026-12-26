package delivery

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/acceptance"
	"github.com/joshsymonds/orrery/internal/delivery/capture"
	"github.com/joshsymonds/orrery/internal/delivery/workspace"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// integratorPolicy names the project's command that makes the commit to
// publish. It runs on the controller's host with that host's own tools.
type integratorPolicy struct {
	Command        []string `json:"command"`
	TimeoutSeconds int64    `json:"timeoutSeconds"`
}

func (p *integratorPolicy) validate() error {
	if p != nil && (len(p.Command) == 0 || strings.TrimSpace(p.Command[0]) == "" || p.TimeoutSeconds <= 0) {
		return errors.New("give the integrator a command and a positive timeoutSeconds")
	}
	return nil
}

// agreedIntegrator runs the command of the agreed policy in a checkout of that
// policy's commit, so a Candidate cannot supply or change it. Without a
// command every accepted revision can be published as it is.
type agreedIntegrator struct{ *Controller }

func (g agreedIntegrator) Suitable(ctx context.Context, repository, policy, revision string) (bool, error) {
	answer, named, err := g.ask(ctx, repository, policy, "suitable", revision)
	if err != nil {
		return false, err
	}
	if !named {
		return true, nil
	}
	if answer != "yes" && answer != "no" {
		return false, fmt.Errorf("the integrator answered %q, want yes or no", answer)
	}
	return answer == "yes", nil
}

func (g agreedIntegrator) Prepare(ctx context.Context, policy string, p acceptance.Proposal) (string, error) {
	data, err := json.Marshal(p)
	if err != nil {
		return "", fmt.Errorf("encode the proposal: %w", err)
	}
	answer, _, err := g.ask(ctx, p.Repository, policy, "prepare", string(data))
	if err != nil {
		return "", err
	}
	if err = workspace.Pin(ctx, p.Repository, answer); err != nil {
		return "", fmt.Errorf("retain the commit %q of the integrator: %w", answer, err)
	}
	return answer, nil
}

// ask returns the last line of the command's output, and whether the policy
// names a command at all.
func (g agreedIntegrator) ask(ctx context.Context, repository, policy string, args ...string) (string, bool, error) {
	if policy == "" {
		return "", false, nil
	}
	p, err := loadPolicy(ctx, repository, policy)
	if err != nil || p == nil || p.Integrator == nil {
		return "", false, err
	}
	execution, now := "integrate-"+rand.Text(), g.now()
	argv, limit := slices.Concat(p.Integrator.Command, args), seconds(p.Integrator.TimeoutSeconds)
	result, err := g.runOnce(ctx, &job{
		Root: g.root, Repo: repository, Dir: filepath.Join(g.root, "attempt-"+execution), Argv: argv,
		Attempt: &v1.CommandAttempt{
			Id: execution, Execution: execution, Actor: controllerActor, Host: g.host,
			Submitted: now.UnixMilli(), Started: now.UnixMilli(), Deadline: now.Add(limit).UnixMilli(),
			Origin: operationOrigin,
			Manifest: &v1.InputManifest{
				Revision: policy, Directory: ".", Argv: displayArgs(argv), TimeoutSeconds: int64(limit / time.Second),
			},
		},
	}, limit)
	if err != nil {
		return "", true, fmt.Errorf("run the integrator: %w", err)
	}
	if result.ExitCode != 0 {
		return "", true, fmt.Errorf(
			"the integrator stopped with exit %d: %s",
			result.ExitCode,
			capture.Summary(result.Text),
		)
	}
	lines := strings.Split(strings.TrimSpace(result.Text), "\n")
	return strings.TrimSpace(lines[len(lines)-1]), true, nil
}

package delivery

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/capture"
	fleet "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
)

const ordinary = "session command"

func (p *profile) allows(host string) bool {
	return p.Public.Host == host || len(p.Values)+len(p.Files) == 0 ||
		slices.Contains(p.Public.GetRecipe().GetBindingHosts(), host)
}

func validExecution(id string) bool {
	return id != "" && filepath.IsLocal(id) && !strings.ContainsAny(id, "./")
}

// NodeCommand handles authenticated fleet requests. Only stage installs a
// request. A lost spool after staging never authorizes another execution.
func NodeCommand(ctx context.Context, stateDir, scope string, q *fleet.CommandWork) (*fleet.CommandAnswer, error) {
	id := q.Execution
	if !validExecution(id) {
		return nil, errors.New("invalid command identity")
	}
	root := filepath.Join(stateDir, "delivery")
	dir := filepath.Join(root, "commands", id)
	if err := checkNodeControl(root, dir, q); err != nil {
		return nil, err
	}
	c := &Controller{root: root, WorkerScope: scope}
	answer := &fleet.CommandAnswer{Root: root}
	switch q.Operation {
	case projectCommand:
		project, err := nodeProject(ctx, q.Directory)
		answer.Project = project
		return answer, err
	case sampleCommand:
		return answer, nodeSample(root, answer, q)
	case fleet.CommandOperation_COMMAND_OPERATION_CHECKOUT:
		source, err := roleCheckout(ctx, q)
		answer.Source = source
		return answer, err
	case snapshotCommand:
		return answer, nodeSnapshot(ctx, dir, q, answer)
	case reserveCommand:
		answer.Staged = exists(dir, "request")
		if answer.Staged {
			nodeEvidence(dir, answer)
		}
		return answer, errors.Join(holder.PrepareDir(dir))
	case stageCommand:
		return answer, stageNode(root, dir, q)
	case cleanCommand:
		return answer, cleanNode(ctx, dir)
	case cancelCommand:
		if err := endNode(dir); err != nil {
			return nil, err
		}
	case probeCommand, waitCommand:
	default:
		return nil, errors.New("unknown command operation")
	}
	return c.answerCommand(ctx, q, dir, answer)
}

// A controller can reconnect between checking the target and sending a
// control. Match the staged identity before acting, including on cancellation.
func checkNodeControl(root, dir string, q *fleet.CommandWork) error {
	if q.Operation == stageCommand || q.Request == nil {
		return nil
	}
	a := q.Request.Attempt
	p := a.GetPlacement()
	if q.Request.RootId == "" || q.Request.RootId != sourceID(root) ||
		a.GetExecution() != q.Execution || p.GetFence() == 0 || p.Boot == "" {
		return errors.New("invalid scheduled control")
	}
	var j job
	err := readPrivate(filepath.Join(dir, "request"), &j)
	if errors.Is(err, os.ErrNotExist) {
		return nil // Missing spools still need cleanup and lost-result handling.
	}
	if err != nil {
		return fmt.Errorf("check scheduled placement: %w", err)
	}
	saved := j.Attempt.GetPlacement()
	if j.RootID != q.Request.RootId || j.Attempt.GetExecution() != q.Execution || j.Attempt.Host != a.Host ||
		saved.GetFence() != p.Fence || saved.GetBoot() != p.Boot {
		return errors.New("scheduled placement changed")
	}
	return nil
}

func (c *Controller) answerCommand(
	ctx context.Context,
	q *fleet.CommandWork,
	dir string,
	answer *fleet.CommandAnswer,
) (*fleet.CommandAnswer, error) {
	id := q.Execution
	var r *receipt
	var err error
	if q.Operation == waitCommand {
		r, err = c.monitor(ctx, dir, id)
	} else {
		r, err = c.probe(ctx, dir, id)
	}
	nodeEvidence(dir, answer)
	if errors.Is(err, errAwait) {
		return answer, nil
	}
	if err != nil {
		return nil, err
	}
	r.Execution = id
	if r.Fence == 0 && answer.Fence != 0 {
		r.Fence = answer.Fence
		r.Acknowledged = answer.Acknowledged
		var j job
		if readPrivate(filepath.Join(dir, "request"), &j) == nil {
			r.Boot = j.Attempt.Placement.GetBoot()
		}
	}
	answer.Receipt = encodeReceiptData(r)
	return answer, nil
}

// endNode cancels a command. The controller that ends it takes the judgement of
// the result, so the host must not judge it afterwards, whether or not the
// command has ended yet.
func endNode(dir string) error {
	if !exists(dir, "request") {
		return nil
	}
	if err := judgeOnHost(dir); err != nil {
		return err
	}
	if exists(dir, "receipt") {
		return nil
	}
	return markOnce(dir, "cancel")
}

func stageNode(root, dir string, q *fleet.CommandWork) error {
	j, err := decodeJob(q)
	if err != nil {
		return err
	}
	if failure := holder.PrepareDir(dir); failure != nil {
		return fmt.Errorf("prepare node spool: %w", failure)
	}
	lock, err := holder.Lock(filepath.Join(dir, "stage.lock"))
	if err != nil {
		return fmt.Errorf("stage command: %w", err)
	}
	defer lock.Close()
	if exists(dir, "request") {
		if j.Source != nil {
			var saved job
			if readPrivate(filepath.Join(dir, "request"), &saved) != nil ||
				saved.Attempt.Placement.GetFence() != j.Attempt.Placement.Fence ||
				digestOf(saved.Source) != digestOf(j.Source) ||
				!slices.Equal(saved.Argv, j.Argv) {
				return errors.New("scheduled identity changed")
			}
		}
		return nil
	}
	if exists(dir, cancelFile) {
		return errors.New("command already cancelled")
	}
	if j.Source != nil &&
		(j.RootID != sourceID(root) || j.Attempt.Placement.Boot != bootID() || j.Dir != filepath.Join(dir, "work", "checkout")) {
		return errors.New("wrong scheduled host")
	}
	j.Root = root

	return persist(filepath.Join(dir, "request"), j)
}

// The capture caller and recovery scan can both collect a receipt.
// Wait for the other cleanup without relaxing the worker lease.
func lockForCleanup(ctx context.Context, dir string) (*os.File, error) {
	path := filepath.Join(dir, "stage.lock")
	for {
		stage, err := holder.Lock(path)
		if err == nil {
			return stage, nil
		}
		if !errors.Is(err, holder.ErrLocked) {
			return nil, fmt.Errorf("lock command for cleanup: %w", err)
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("wait for staging: %w", ctx.Err())
		case <-time.After(refresh):
		}
	}
}

func cleanNode(ctx context.Context, dir string) error {
	// Serialize with staging even if the original spool has disappeared.
	if err := holder.PrepareDir(dir); err != nil {
		return fmt.Errorf("prepare cleanup: %w", err)
	}
	stage, err := lockForCleanup(ctx, dir)
	if err != nil {
		return err
	}
	defer stage.Close()
	var j job
	path := filepath.Join(dir, "request")
	err = readPrivate(path, &j)
	missing := errors.Is(err, os.ErrNotExist)
	if err != nil && !missing {
		return err
	}
	if !missing && (!j.OnNode || j.Attempt == nil || j.spool() != dir) {
		return errors.New("foreign command spool")
	}
	if missing || j.Source != nil {
		if failure := fenceCleanup(dir, filepath.Base(dir)); failure != nil {
			return failure
		}
	}
	if missing {
		return errors.Join(os.RemoveAll(filepath.Join(dir, "work")), os.RemoveAll(filepath.Join(dir, "tmp")))
	}
	return j.removeInputs(dir)
}

func (j *job) removeInputs(dir string) error {
	// A read has no guard, so no record waits for it on this host. The
	// controller keeps its own receipt, and nothing asks for this spool again.
	if j.Attempt.GetGuard() == nil && j.Attempt.GetOrigin() == operationOrigin {
		eraseFiles(j.Dir, dir)
		if err := os.RemoveAll(dir); err != nil {
			return fmt.Errorf("remove read spool: %w", err)
		}
		return nil
	}
	eraseFiles(j.Dir, dir)
	if err := os.RemoveAll(filepath.Join(dir, "tmp")); err != nil {
		return fmt.Errorf("remove scratch: %w", err)
	}
	if j.Disposable {
		if err := os.RemoveAll(filepath.Join(dir, "work")); err != nil {
			return fmt.Errorf("remove command checkout: %w", err)
		}
	}
	j.Profile = nil
	j.Argv = nil
	return persist(filepath.Join(dir, "request"), j)
}

func markOnce(dir, name string) error {
	err := mark(dir, name)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	return err
}

// Fence delayed probes before erasing the request's private inputs.
func fenceCleanup(dir, id string) error {
	if failure := markOnce(dir, cancelFile); failure != nil {
		return failure
	}
	lock, err := holder.Lock(filepath.Join(dir, "lock"))
	if err != nil {
		return fmt.Errorf("wait for scheduled worker: %w", err)
	}
	defer lock.Close()
	// Neither a missing request nor a terminal receipt proves processes stopped.
	if failure := capture.ReapExecution(id); failure != nil {
		return fmt.Errorf("reap scheduled command: %w", failure)
	}
	return nil
}

package delivery

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	fleet "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
)

const ordinary = "session command"

func (p *profile) allows(host string) bool {
	return p.Public.Host == host || len(p.Values)+len(p.Files) == 0 ||
		slices.Contains(p.Public.GetRecipe().GetBindingHosts(), host)
}

// NodeCommand handles authenticated fleet requests. Only stage installs a
// request. A lost spool after staging never authorizes another execution.
func NodeCommand(ctx context.Context, stateDir, scope string, q *fleet.CommandWork) (*fleet.CommandAnswer, error) {
	id := q.Execution
	if id == "" || !filepath.IsLocal(id) || strings.ContainsAny(id, "./") {
		return nil, errors.New("invalid command identity")
	}
	root := filepath.Join(stateDir, "delivery")
	dir := filepath.Join(root, "commands", id)
	c := &Controller{root: root, WorkerScope: scope}
	answer := &fleet.CommandAnswer{Root: root}
	switch q.Operation {
	case reserveCommand:
		answer.Staged = exists(dir, "request")
		return answer, errors.Join(holder.PrepareDir(dir))
	case stageCommand:
		return answer, stageNode(root, dir, q)
	case cleanCommand:
		return answer, cleanNode(dir)
	case cancelCommand:
		if err := endNode(dir); err != nil {
			return nil, err
		}
	case probeCommand, waitCommand:
	default:
		return nil, errors.New("unknown command operation")
	}
	var r *receipt
	var err error
	if q.Operation == waitCommand {
		r, err = c.monitor(ctx, dir, id)
	} else {
		r, err = c.probe(ctx, dir, id)
	}
	if errors.Is(err, errAwait) {
		return answer, nil
	}
	if err != nil {
		return nil, err
	}
	r.Execution = id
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
		return nil
	}
	j.Root = root

	return persist(filepath.Join(dir, "request"), j)
}

func cleanNode(dir string) error {
	var j job
	if !exists(dir, "request") {
		return nil
	}
	path := filepath.Join(dir, "request")
	if err := readPrivate(path, &j); err != nil {
		return err
	}
	if !j.OnNode || j.spool() != dir {
		return errors.New("foreign command spool")
	}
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
	return persist(path, &j)
}

func markOnce(dir, name string) error {
	err := mark(dir, name)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	return err
}

package delivery

import (
	"context"
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/joshsymonds/orrery/internal/delivery/capture"
	"github.com/joshsymonds/orrery/internal/delivery/workspace"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func (c *Controller) checks(ctx context.Context, s *state) {
	for _, k := range s.Candidates {
		if !s.current(k) || len(k.Checks) >= len(s.agreement().Checks) {
			continue
		}
		if !slices.ContainsFunc(s.Reviews, func(r *v1.Review) bool { return r.Candidate == k.Submission.Id }) {
			continue
		}
		key := fmt.Sprintf("%s/%s/%d", s.id, k.Submission.Id, len(k.Checks))
		if _, exists := c.checking.LoadOrStore(key, true); exists {
			continue
		}
		c.wg.Go(func() {
			defer c.checking.Delete(key)
			if err := c.runCheck(ctx, s, k); err != nil && ctx.Err() == nil {
				c.log.ErrorContext(ctx, "mandatory check", "error", err)
			}
		})
	}
}

func (c *Controller) runCheck(ctx context.Context, before *state, k *v1.Candidate) error {
	a := before.agreement()
	n := len(k.Checks)
	id := k.Submission.Id
	// The slash cannot occur in an operation id. Separate the namespaces
	// even when the author chooses a name that resembles a check.
	checkID := fmt.Sprintf("check/%s/%d", id, n)
	dir := filepath.Join(c.root, fmt.Sprintf("check-%x", sha256.Sum256([]byte(before.id+"/"+checkID))))
	argv := []string{"sh", "-ec", a.Checks[n]}
	err := workspace.Checkout(ctx, a.Repository, dir, k.Revision)
	var result capture.Result
	if err == nil {
		result, err = capture.Run(ctx, dir, argv)
	}
	if err != nil {
		result = capture.Sanitize(err.Error())
		result.ExitCode = -1
	}
	before.gate.Lock()
	defer before.gate.Unlock()
	s, err := c.load(ctx, before.id)
	if err != nil {
		return err
	}
	actual := s.candidate(id)
	if len(actual.Checks) != n {
		return nil
	}
	sub := subject(candidateKind, id)
	obs := c.observation(s, "controller", checkID, k.Revision, sub, argv, result)
	obs.Generation = k.Generation
	actual.Checks = append(actual.Checks, obs.Id)
	c.history(s, "controller", "", "mandatory check", obs.Id, sub)
	if s.current(actual) {
		if result.ExitCode != 0 {
			s.inform(s.change(k.Submission.Changes[0]), obs.Id, "mandatory check failed")
		}
		s.offer(actual)
	}
	if failure := c.save(ctx, s); failure != nil {
		return failure
	}
	c.cleanup(ctx, a.Repository, dir)
	return nil
}

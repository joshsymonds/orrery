package delivery

import (
	"context"
	"fmt"
	"slices"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery/acceptance"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

const shippingOrigin = "shipping"

// Project the release policy for selection and acceptance. Never execute a
// historical agreement's retired Candidate commands.
func (s *state) shippingAgreements(p *shippingPolicy) []*v1.AgreeRequest {
	agreements := slices.Clone(s.Agreements)
	for n, original := range agreements {
		a := proto.CloneOf(original)
		a.Checks = nil
		if int64(n+1) == s.Generation && p != nil {
			a.Checks = p.Local
		}
		agreements[n] = a
	}
	return agreements
}

func (s *state) shippingRecord(ctx context.Context) (acceptance.Record, error) {
	_, p, err := s.controller.laneOf(ctx, s)
	if err != nil {
		return acceptance.Record{}, err
	}
	d := proto.CloneOf(s.Design)
	d.Agreements = s.shippingAgreements(p)
	for i, k := range s.Candidates {
		d.Candidates[i] = s.shippingCandidate(k, d.Agreements[len(d.Agreements)-1].Checks)
	}
	return acceptance.Record{Design: d, Version: s.version}, nil
}

func (s *state) shippingID(k *v1.Candidate, slot int, command string) string {
	return fmt.Sprintf(
		"%s/%s/%d/%d/%s",
		shippingOrigin,
		k.Submission.Id,
		slot,
		s.Generation,
		identity(command, k.Revision, s.Environment.GetVersion()),
	)
}

// A pending or uncertain attempt owns its slot until reconciled.
func (s *state) nextShippingCheck(k *v1.Candidate, checks []string) int {
	for n := range checks {
		a := s.attempt(s.shippingID(k, n, checks[n]))
		if a == nil {
			return n
		}
		if a.Status.Phase != passed {
			return -1
		}
	}
	return len(checks)
}

func (s *state) shippingCandidate(k *v1.Candidate, checks []string) *v1.Candidate {
	if len(k.Checks) == 0 {
		return k
	}
	projected := proto.CloneOf(k)
	projected.Checks = slices.DeleteFunc(projected.Checks, func(id string) bool {
		n := checkIndex(id)
		return n < 0 || n >= len(checks) || id != s.shippingID(k, n, checks[n])
	})
	return projected
}

func (s *state) staleShippingCheck(a *v1.CommandAttempt) bool {
	return s.closed() || s.Generation != a.Agreement || a.Manifest.Environment != s.Environment.GetVersion() ||
		!s.publishable(s.candidate(a.Subject.Id))
}

func (c *Controller) localChecks(ctx context.Context, designs []*state, p *shippingPolicy) error {
	if p == nil || len(p.Local) == 0 {
		return nil
	}
	for _, d := range designs {
		if d.combination() != nil || d.closed() {
			continue
		}
		if err := c.change(ctx, d.id, func(s *state) bool {
			return s.version == d.version && c.queueShippingCheck(s, p.Local, nil)
		}); err != nil {
			return err
		}
	}
	return nil
}

func (c *Controller) queueShippingCheck(s *state, checks []string, sources []*state) bool {
	if s.Execution != active || s.closed() || !s.ships() || !s.agreement().AuthorizeWork {
		return false
	}
	for _, k := range s.Candidates {
		r := s.release(k.Submission.Id)
		if !s.publishable(k) || len(s.destinations(k)) == 0 && !s.operates(r) {
			continue
		}
		if checked(r) {
			continue
		}
		slot := s.nextShippingCheck(k, checks)
		if slot < 0 || slot == len(checks) {
			continue
		}
		c.startShippingCheck(s, k, slot, checks[slot], sources)
		return true
	}
	return false
}

// checked reports a Release that is past its local checks. One can predate its
// project's first policy. It still needs the policy's local checks before the
// queue can admit it, and before each guarded operation outside the queue.
func checked(r *v1.Release) bool {
	return r != nil && (r.Released || r.Batch != "" || len(r.Attempts) > 0 && !operated(r))
}

// operates reports work that ships by guarded operations without a destination
// that anybody named for it.
func (s *state) operates(r *v1.Release) bool {
	return s.owesPublication() && len(s.resources()) > 0 || len(r.GetTransitions()) > 0
}

// A combination may already have a passing check from a member at the
// identical revision. Load those records only when a check is due.
func (c *Controller) combinationChecks(ctx context.Context, s *state, b *v1.ShippingBatch) (bool, error) {
	checks := s.agreement().Checks
	k := s.carries(b)
	if len(checks) == 0 || !s.publishable(k) {
		return false, nil
	}
	if slot := s.nextShippingCheck(k, checks); slot < 0 || slot == len(checks) {
		return false, nil
	}
	var sources []*state
	for _, m := range b.Members {
		if m.Revision != k.Revision {
			continue
		}
		source, err := c.load(ctx, m.Design)
		if err != nil {
			return false, err
		}
		sources = append(sources, source)
	}
	return c.queueShippingCheck(s, checks, sources), nil
}

// Match the original command by its identity, even if the recorded argv
// was redacted. A later contradictory result invalidates an earlier pass.
func (s *state) exactShippingCheck(
	want *v1.CommandAttempt,
	slot int,
	command string,
) (*v1.CommandAttempt, *v1.Observation) {
	for _, a := range slices.Backward(s.Attempts) {
		if a.Origin != shippingOrigin || a.Host != want.Host || a.Agreement != s.Generation ||
			a.Manifest.GetRevision() != want.Manifest.Revision || a.Manifest.Environment != want.Manifest.Environment {
			continue
		}
		k := s.candidate(a.Subject.Id)
		if k == nil || a.Id != s.shippingID(k, slot, command) {
			continue
		}
		if a.Ended == 0 || a.Cancel != "" || a.Status.Phase != passed {
			return nil, nil
		}
		return a, s.passingObservation(a.Observation)
	}
	return nil, nil
}

func (c *Controller) reuseShippingCheck(s *state, k *v1.Candidate, a, from *v1.CommandAttempt, known *v1.Observation) {
	a.Started, a.Ended, a.Manifest = from.Started, from.Ended, proto.CloneOf(from.Manifest)
	o := proto.CloneOf(known)
	o.Id, o.Attempt, o.Generation = a.Id, a.Id, a.Agreement
	o.Evidence.Subject = a.Subject
	o.Evidence.Observations = []string{known.Id}
	o.Evidence.Limitations = "Reused a pass by " + known.Evidence.Subject.GetId() + " on the same revision, command and environment."
	s.Observations = append(s.Observations, o)
	a.Observation = o.Id
	assess(a.Status, passed, "reused "+known.Id, o.Id, c.now().UnixMilli())
	k.Checks = append(k.Checks, o.Id)
	c.history(s, controllerActor, "", "shipping check reused", o.Id+" from "+known.Id, a.Subject)
	s.offerRelease(k)
}

func (c *Controller) startShippingCheck(s *state, k *v1.Candidate, slot int, command string, sources []*state) {
	now := c.now().UnixMilli()
	id := s.shippingID(k, slot, command)
	a := &v1.CommandAttempt{
		Id:        id,
		Actor:     controllerActor,
		Agreement: s.Generation,
		Host:      c.host,
		Submitted: now,
		Subject:   subject(candidateKind, k.Submission.Id),
		Origin:    shippingOrigin,
		Status:    status(pending, "queued", id, now),
		Manifest: &v1.InputManifest{
			Revision:    k.Revision,
			Directory:   ".",
			Environment: s.Environment.GetVersion(),
			Argv:        []string{"sh", shellFlags, command},
		},
	}
	for _, source := range append([]*state{s}, sources...) {
		if from, o := source.exactShippingCheck(a, slot, command); o != nil {
			c.reuseShippingCheck(s, k, a, from, o)
			break
		}
	}
	s.Attempts = append(s.Attempts, a)
}

func (s *state) passingObservation(id string) *v1.Observation {
	for _, o := range s.Observations {
		if o.Id == id && o.ExitCode != nil && *o.ExitCode == 0 {
			return o
		}
	}
	return nil
}

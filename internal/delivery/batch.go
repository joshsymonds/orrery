package delivery

import (
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

const (
	pending    = "pending"
	waiting    = "waiting"
	stopped    = "stopped"
	superseded = "superseded"
	passed     = "passed"
	failed     = "failed"
	uncertain  = "uncertain"
	finished   = "finished"
)

func status(phase, reason, source string, now int64) *v1.ExecutionStatus {
	st := &v1.ExecutionStatus{Generation: 1}
	assess(st, phase, reason, source, now)
	return st
}

func assess(st *v1.ExecutionStatus, phase, reason, source string, now int64) {
	if st.Phase == phase && st.ObservedGeneration == st.Generation && st.Condition.GetReason() == reason &&
		st.Condition.GetSource() == source {
		return
	}
	st.Phase = phase
	st.ObservedGeneration = st.Generation
	fact := &v1.Condition{Name: "Complete", Generation: st.Generation, Source: source, UnixMillis: now, Reason: reason}
	if phase != uncertain {
		fact.Value = proto.Bool(phase != pending && phase != waiting && phase != running)
	}
	st.Condition = fact
}

func (s *state) attempt(id string) *v1.CommandAttempt {
	for _, a := range s.Attempts {
		if a.Id == id {
			return a
		}
	}
	return nil
}

func (s *state) batch(id string) *v1.RetryBatch {
	for _, b := range s.Batches {
		if b.Id == id {
			return b
		}
	}
	return nil
}

func (s *state) retrying(id string) *v1.CommandAttempt {
	for _, a := range s.Attempts {
		if a.Previous == id && a.Ended == 0 {
			return a
		}
	}
	return nil
}

func (s *state) canRetry(i *v1.Invocation, k *v1.Candidate) bool {
	return i == nil || i.Role == director || i.Role == engineer && slices.Contains(k.Submission.Changes, i.Subject.Id)
}

func (c *Controller) retries(s *state, i *v1.Invocation, id string, q *v1.RetryChecks) (*v1.RetryBatch, error) {
	if err := s.validateRetry(i, q); err != nil {
		return nil, err
	}

	if _, err := c.commandHost(s, i, q.Host); err != nil {
		return nil, err
	}
	b := &v1.RetryBatch{
		Id:        id,
		Agreement: s.Generation,
		Actor:     owner,
		Revisions: map[string]string{},
		Status:    status(pending, "queued", id, c.now().UnixMilli()),
	}
	if i != nil {
		b.Actor = i.Id
	}
	selected := map[string]bool{}
	for _, k := range s.Candidates {
		name := k.Submission.Id
		if len(q.Candidates) > 0 && !slices.Contains(q.Candidates, name) {
			continue
		}
		if !s.current(k) || !s.canRetry(i, k) {
			continue
		}
		if len(q.Observations) == 0 {
			selected[name] = true
			b.Revisions[name] = k.Revision
		}
		c.addSlots(s, k, q, b, selected)
	}
	for _, target := range slices.Concat(q.Candidates, q.Observations) {
		if !selected[target] {
			return nil, stale("select only current Candidates or failed mandatory checks within your commission")
		}
	}
	s.Batches = append(s.Batches, b)
	c.updateBatches(s)
	return b, nil
}

func (s *state) passed(k *v1.Candidate, id string) bool {
	return slices.ContainsFunc(s.Observations, func(o *v1.Observation) bool { return passedCheck(k, id, o) })
}

func (c *Controller) newCheck(s *state, k *v1.Candidate, id, prior string) *v1.CommandAttempt {
	now := c.now().UnixMilli()
	a := &v1.CommandAttempt{
		Id:        id,
		Previous:  prior,
		Actor:     "controller",
		Agreement: s.Generation,
		Candidate: k.Submission.Id,
		Host:      c.placementHost(s),
		Submitted: now,
		Subject:   subject(candidateKind, k.Submission.Id),
		Origin:    "mandatory",
		Status: status(
			pending,
			"queued",
			id,
			now,
		),
		Manifest: &v1.InputManifest{
			Revision:       k.Revision,
			Directory:      ".",
			Environment:    s.Environment.GetVersion(),
			TimeoutSeconds: int64(s.agreement().CheckTimeoutSeconds),
		},
	}
	s.Attempts = append(s.Attempts, a)
	return a
}

func (c *Controller) updateBatches(s *state) {
	notified := map[string]bool{}
	for _, b := range s.Batches {
		if b.Status.Phase != pending && b.Status.Phase != waiting {
			continue
		}
		unresolved := s.countBatch(b)

		if len(b.Outstanding) > 0 {
			if reason := s.batchPrerequisite(b); reason != "" {
				assess(b.Status, waiting, reason, b.Id, c.now().UnixMilli())
			} else if b.Status.Phase == waiting {
				assess(b.Status, pending, "queued", b.Id, c.now().UnixMilli())
			}
			continue
		}
		detail := fmt.Sprintf("retry batch %s complete %v", b.Id, b.Counts)
		assess(b.Status, finished, detail, b.Id, c.now().UnixMilli())
		if len(unresolved) == 0 || s.closed() || s.Generation != b.Agreement {
			continue
		}
		b.Notified = true
		if notified[b.Actor] {
			continue
		}
		notified[b.Actor] = true
		cause := "mandatory check failed · " + detail + " " + strings.Join(unresolved, ", ")
		i := s.invocation(b.Actor)
		switch {
		case i == nil:
			s.notify(owner, b.Id, cause)
		case i.Role == director:
			s.direct(b.Id, cause, s.agreement().Base)
		default:
			s.inform(s.change(i.Subject.Id), b.Id, cause)
		}
	}
}

func (c *Controller) stopBatch(s *state, i *v1.Invocation, id string) error {
	b := s.batch(id)
	if b == nil || i != nil && b.Actor != i.Id {
		return denied("choose your own batch")
	}
	if b.Status.GetCondition().GetValue() {
		return stale("batch already complete")
	}
	b.Status.Generation++
	assess(b.Status, stopped, "interest withdrawn", id, c.now().UnixMilli())
	for _, key := range b.Outstanding {
		shared := slices.ContainsFunc(s.Batches, func(other *v1.RetryBatch) bool {
			return other != b && other.Status.Phase != stopped && slices.Contains(other.Attempts, key)
		})
		if !shared && s.attempt(key).Started == 0 {
			s.stopCheck(key)
		}
	}
	b.Outstanding = nil
	return nil
}

func (c *Controller) retryAction(s *state, i *v1.Invocation, id string, q *v1.RetryChecks, out *v1.ActResponse) error {
	b, err := c.retries(s, i, id, q)
	out.Batch = b
	return err
}

func (c *Controller) ownerBatch(s *state, id string, q *v1.RetryChecks, out *v1.ControlResponse) error {
	b, err := c.retries(s, nil, id, q)
	out.Batch = b
	return err
}

func (c *Controller) addSlots(
	s *state,
	k *v1.Candidate,
	q *v1.RetryChecks,
	b *v1.RetryBatch,
	selected map[string]bool,
) {
	name := k.Submission.Id
	for n, slot := range s.requiredChecks(k) {
		if len(q.Observations) > 0 && (slot == "" || !slices.Contains(q.Observations, slot)) {
			continue
		}
		if slot == "" {
			b.Excluded = append(b.Excluded, fmt.Sprintf("%s/%d: initial check outstanding", name, n))
			continue
		}
		if s.passed(k, slot) {
			b.Preserved = append(b.Preserved, slot)
			continue
		}
		selected[slot] = true
		b.Revisions[name] = k.Revision
		a := s.retrying(slot)
		if a == nil {
			key := fmt.Sprintf("check/%s/%d/r%d", name, n, len(s.Attempts)+1)
			a = c.newCheck(s, k, key, slot)
			if q.Host != "" {
				a.Host = q.Host
			}
		} else {
			b.Joined = append(b.Joined, a.Id)
		}
		b.Attempts = append(b.Attempts, a.Id)
	}
}

func (s *state) countBatch(b *v1.RetryBatch) []string {
	b.Counts = map[string]int64{}
	b.Outstanding = nil
	var unresolved []string
	for _, id := range b.Attempts {
		a := s.attempt(id)
		b.Counts[a.Status.Phase]++
		if a.Ended == 0 {
			b.Outstanding = append(b.Outstanding, id)
		} else if a.Status.Phase != passed && a.Status.Phase != superseded {
			unresolved = append(unresolved, id)
		}
	}
	return unresolved
}

func (s *state) validateRetry(i *v1.Invocation, q *v1.RetryChecks) error {
	if q == nil || s.Execution != active || s.closed() {
		return stale("retry under active authority")
	}
	if i != nil && i.Role != director && i.Role != engineer {
		return denied("only an Engineer or Director can request checks")
	}
	if len(q.Candidates) > 0 && len(q.Observations) > 0 {
		return invalid("choose Candidates or failed Observations")
	}
	return nil
}

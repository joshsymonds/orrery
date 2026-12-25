package delivery

import (
	"fmt"
	"slices"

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

func (s *state) canRetry(i *v1.Invocation, k *v1.Candidate) bool {
	return i == nil || i.Role == director || i.Role == engineer && slices.Contains(k.Submission.Changes, i.Subject.Id)
}

// Reconstruct an interrupted historical command to record its outcome only.
func (c *Controller) newCheck(s *state, k *v1.Candidate, id, prior string) *v1.CommandAttempt {
	now := c.now().UnixMilli()
	a := &v1.CommandAttempt{
		Id:        id,
		Previous:  prior,
		Actor:     controllerActor,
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
	for _, b := range s.Batches {
		if b.Status.Phase != pending && b.Status.Phase != waiting {
			continue
		}
		s.countBatch(b)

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

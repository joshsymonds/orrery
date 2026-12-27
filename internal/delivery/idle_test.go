package delivery

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/rollout"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// Recover an earlier record whose last contribution had no receiver.
// There is no outstanding invocation or wait to drive recovery.
func TestIdleRecovery(t *testing.T) {
	f := newCheckFixture(t, "", nil)
	s := f.state(t)
	s.agreement().AuthorizeWork = true
	s.Candidates, s.Reviews = nil, nil
	ch := s.Changes[0]
	ch.Phase, ch.Candidate = availablePhase, ""
	e := s.invocation(ch.Engineer)
	e.Generation, e.Status, e.State = s.Generation, ready, ended
	e.Revision, ch.Revision = s.agreement().Base, s.agreement().Base
	f.history(s, e.Id, "", "return", ready, e.Subject)
	if err := f.save(t.Context(), s); err != nil {
		t.Fatal(err)
	}

	f.settle(t)
	s = f.state(t)
	if len(s.Invocations) != 2 || s.Invocations[1].Role != director || s.Invocations[1].State != queued {
		t.Fatal("missing Director for stranded work", s.Invocations)
	}
	d := s.Invocations[1]
	d.State, d.Status = ended, done
	f.history(s, d.Id, "", "return", done, d.Subject)
	if err := f.save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	f.settle(t)
	s = f.state(t)
	if len(s.Invocations) != 2 || len(s.Notices) != 1 || s.Notices[0].Recipient != owner ||
		s.Notices[0].Source != d.Id {
		t.Fatal("missing owner notice", s.Invocations, s.Notices)
	}
	s.Notices[0].Acknowledged = true
	if err := f.save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	f.settle(t)
	if f.state(t).version != s.version {
		t.Fatal("recovery rewrote an unchanged stall")
	}
}

func idleDesign() (*Controller, *state, *v1.Invocation) {
	c := &Controller{now: time.Now}
	s := sampleState()
	s.record = &v1.DeliveryRecord{Design: s.Design}
	s.agreement().AuthorizeWork = true
	d := s.enqueue(director, "agreement", s.agreement().Base, subject(designKind, s.id))
	d.State, d.Status = ended, done
	c.history(s, d.Id, "", "return", done, d.Subject)
	return c, s, d
}

func TestIdleDirector(t *testing.T) {
	c, s, d := idleDesign()
	if !c.recoverIdle(s) || len(s.Invocations) != 1 || len(s.Notices) != 1 || s.Notices[0].Source != d.Id {
		t.Fatal("authorized Design left uncommissioned", s.Design)
	}
	c.history(s, owner, "unrelated", "signal", "device", d.Subject)
	if c.recoverIdle(s) {
		t.Fatal("repeated the same handoff")
	}

	// The owner can still intervene. A new turn has its own obligation.
	next := s.direct("clarify", "owner message", d.Base)
	next.State, next.Status = ended, done
	c.history(s, next.Id, "", "return", done, next.Subject)
	if !c.recoverIdle(s) || len(s.Notices) != 2 || s.Notices[1].Source != next.Id {
		t.Fatal("new stall hidden by earlier handoff", s.Design)
	}
}

func TestIdleHolds(t *testing.T) {
	for name, change := range map[string]func(*state, *v1.Invocation){
		"discussion": func(s *state, d *v1.Invocation) { s.agreement().AuthorizeWork, d.Discussion = false, true },
		"paused":     func(s *state, _ *v1.Invocation) { s.Execution = paused },
		"withdrawn":  func(s *state, _ *v1.Invocation) { s.Execution = withdrawn },
		"delivered":  func(s *state, _ *v1.Invocation) { s.Delivered = &v1.Fulfillment{} },
		"combination": func(s *state, _ *v1.Invocation) {
			s.record.Combination = &v1.ShippingBatch{State: batchActive}
		},
		"stopped":     func(_ *state, d *v1.Invocation) { d.Stopped = true },
		"failed":      func(_ *state, d *v1.Invocation) { d.Fault = "interrupted" },
		"stale":       func(_ *state, d *v1.Invocation) { d.Generation-- },
		"environment": func(s *state, _ *v1.Invocation) { s.Environment = &v1.ProjectEnvironment{} },
		"preparation": func(s *state, _ *v1.Invocation) { s.record.Prerequisites = map[string]string{"base": "setup"} },
		"command":     func(s *state, _ *v1.Invocation) { s.Attempts = []*v1.CommandAttempt{{Id: "check"}} },
		"successor":   func(s *state, _ *v1.Invocation) { s.direct("decision", "question", "base") },
		"engineer": func(s *state, _ *v1.Invocation) {
			ch := &v1.Change{Generation: s.Generation, Commission: &v1.Commission{Id: "render"}}
			s.Changes = append(s.Changes, ch)
			s.assign(ch, "commission")
			s.invocation(ch.Engineer).State = running
		},
		"owner stop": func(s *state, _ *v1.Invocation) {
			ch := &v1.Change{Generation: s.Generation, Commission: &v1.Commission{Id: "render"}}
			s.Changes = append(s.Changes, ch)
			s.assign(ch, "commission")
			e := s.invocation(ch.Engineer)
			e.State, e.Stopped = ended, true
		},
		"wait": func(s *state, d *v1.Invocation) {
			s.Waits = []*v1.Dependency{{Recipient: d.Id, Reason: &v1.Signal{Event: "phone"}}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			c, s, d := idleDesign()
			change(s, d)
			if c.recoverIdle(s) || len(s.Notices) != 0 {
				t.Fatal("unexpected escalation", s.Design)
			}
		})
	}
}

func TestIdleReviewAndPublication(t *testing.T) {
	c, s, _ := idleDesign()
	s.agreement().Artifact = "list"
	ch := &v1.Change{Generation: s.Generation, Commission: &v1.Commission{Id: "render"}, Candidate: "fixed"}
	s.Changes = []*v1.Change{ch}
	s.Candidates = []*v1.Candidate{{
		Generation: s.Generation, Submission: &v1.Submission{Id: "fixed", Changes: []string{"render"}},
	}}
	r := &v1.Review{Generation: s.Generation, Candidate: "fixed", Stage: planning}
	s.Reviews = []*v1.Review{r}
	if c.recoverIdle(s) {
		t.Fatal("interrupted Review between stages")
	}
	r.Sealed, r.Conclusion = 1, v1.Conclusion_CONCLUSION_ACCEPTED
	if c.recoverIdle(s) {
		t.Fatal("preempted shipping lane or missing grant")
	}
	release := &v1.Release{Candidate: "fixed", Waiting: "approval"}
	s.Releases = []*v1.Release{release}
	if c.recoverIdle(s) {
		t.Fatal("overrode publication hold")
	}
	release.Waiting, release.Released, release.Health = "", true, "pending"
	if c.recoverIdle(s) {
		t.Fatal("preempted health checks")
	}
	release.Health, release.Batch = healthy, "batch"
	// Released survives a rollback request. A pending rollback is still
	// work even when the original publication looked healthy.
	data, err := json.Marshal(rollout.State{Effects: []rollout.Effect{{Action: rollout.Rollback}}})
	if err != nil {
		t.Fatal(err)
	}
	s.record.Rollouts = map[string][]byte{"fixed": data}
	if c.recoverIdle(s) {
		t.Fatal("preempted rollback")
	}
	s.record.Rollouts = nil
	if !c.recoverIdle(s) || s.Delivered != nil || r.Conclusion != v1.Conclusion_CONCLUSION_ACCEPTED {
		t.Fatal("lost fulfillment obligation or changed verdict", s.Design)
	}
}

func TestIdleSupersededWork(t *testing.T) {
	c, s, d := idleDesign()
	prior := s.enqueue(director, "agreement", d.Base, d.Subject)
	prior.Generation, prior.State = d.Generation-1, running
	s.Waits = []*v1.Dependency{
		{Recipient: prior.Id, Reason: &v1.Signal{Event: "earlier"}},
		{Recipient: d.Id, Reason: &v1.Signal{Event: "device"}, Satisfied: true, Inline: true},
	}
	if !c.recoverIdle(s) || len(s.Notices) != 1 || s.Notices[0].Source != d.Id {
		t.Fatal("obsolete work or consumed wait hid current stall", s.Design)
	}
}

func TestIdleAlreadyRouted(t *testing.T) {
	c, s, _ := idleDesign()
	ch := &v1.Change{Generation: s.Generation, Commission: &v1.Commission{Id: "render"}}
	s.Changes = []*v1.Change{ch}
	s.assign(ch, "commission")
	e := s.invocation(ch.Engineer)
	e.State, e.Status = ended, blocked
	s.Execution = paused
	c.history(s, e.Id, "", "return", blocked, e.Subject)
	s.blockedEngineer(ch, e)
	if err := s.execution(active); err != nil {
		t.Fatal(err)
	}
	if c.recoverIdle(s) || len(s.Notices) != 1 || s.Notices[0].Recipient != owner {
		t.Fatal("duplicated the paused Engineer handoff", s.Design)
	}
	s.assign(ch, "replacement")
	next := s.invocation(ch.Engineer)
	next.State, next.Status = ended, ready
	c.history(s, next.Id, "", "return", ready, next.Subject)
	if !c.recoverIdle(s) || s.Invocations[len(s.Invocations)-1].Role != director {
		t.Fatal("a prior notice hid a stranded replacement", s.Design)
	}
}

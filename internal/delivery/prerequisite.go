package delivery

import (
	"fmt"
	"slices"
	"strings"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

const readyCondition = "Ready"

func (s *state) blockedRevision(revision string) bool {
	return s.record.GetPrerequisites()[""] != "" || s.record.GetPrerequisites()[revision] != "" ||
		s.Environment != nil && s.Environment.Version == ""
}

func (s *state) batchPrerequisite(b *v1.RetryBatch) string {
	for _, id := range b.Outstanding {
		if a := s.attempt(id); s.blockedRevision(a.Manifest.Revision) {
			if prior := s.attempt(s.record.Prerequisites[a.Manifest.Revision]); prior != nil {
				return prior.Status.Condition.Reason
			}
			return s.Environment.Status.Condition.Reason
		}
	}
	return ""
}

// A checkout-local failure cannot suspend a different revision or prevent
// the Director from hearing the owner. The profile condition summarizes
// readiness and the receipt identifies the work actually held.
func (c *Controller) holdPreparation(s *state, a *v1.CommandAttempt, r *receipt, why string) {
	key := a.Manifest.Revision
	if r.BindingMissing {
		key = ""
	}
	if s.record.Prerequisites[key] != "" {
		return
	}
	if s.record.Prerequisites == nil {
		s.record.Prerequisites = map[string]string{}
	}
	s.record.Prerequisites[key] = a.Id
	st := s.Environment.Status
	assess(st, waiting, why, a.Id, c.now().UnixMilli())
	st.Condition.Name = readyCondition
	var held []string
	for _, i := range s.Invocations {
		if i.State == queued && projectRole(i) && (key == "" || i.Base == key) {
			held = append(held, i.Role+" "+i.Subject.GetId())
		}
	}
	s.notify(
		owner,
		environmentPart,
		fmt.Sprintf("%s: %s. Waiting in %s: %s", a.Id, why, s.id, strings.Join(held, ", ")),
	)
	if a.Subject.GetKind() == candidateKind && key != "" {
		if k := s.candidate(a.Subject.Id); s.current(k) {
			if ch := s.change(k.Assembler); ch != nil {
				s.notify(ch.Engineer, a.Id, why)
			}
		}
	}
}

func (c *Controller) recoverBinding(s *state) bool {
	prior := s.record.GetPrerequisites()[""]
	if prior == "" || s.closed() {
		return false
	}
	e := s.Environment
	var p profile
	if readPrivate(profilePath(c.root, e.Version), &p) != nil || p.Public.GetVersion() != e.Version ||
		p.Public.Host != c.host || p.Source != sourceKey(p.Public) {
		return false
	}
	delete(s.record.Prerequisites, "")
	now := c.now().UnixMilli()
	for _, a := range s.Attempts {
		if a.Status.Phase == waiting && !s.blockedRevision(a.Manifest.Revision) {
			assess(a.Status, pending, "binding restored", prior, now)
		}
	}
	for _, n := range s.Notices {
		if n.Recipient == owner && n.Source == environmentPart && strings.HasPrefix(n.Cause, prior+":") {
			n.Acknowledged = true
		}
	}
	s.restoreReadiness(now)
	c.updateBatches(s)
	return true
}

func (s *state) restoreReadiness(now int64) {
	e := s.Environment
	assess(e.Status, "ready", "binding restored", e.Version, now)
	for _, a := range slices.Backward(s.Attempts) {
		if s.record.Prerequisites[a.Manifest.Revision] == a.Id {
			assess(e.Status, waiting, a.Status.Condition.Reason, a.Id, now)
			break
		}
	}
	e.Status.Condition.Name = readyCondition
}

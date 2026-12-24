package integration_test

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestDeliveryFollowupReplacement(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	rev := e.commit(t, `sed -i 's/:-null/-/' list`)
	e.run(t, fields{"argv": []string{"sh", "-c", "echo partial >example"}}, true)
	p.control(t, "replace", "replaceEngineer", "render")
	next := p.next(t, "Engineer", "replacement")
	if !strings.Contains(next.Prompt, "uncommitted") || !strings.Contains(next.Prompt, e.Session) {
		t.Error("replacement missing the previous checkout's uncommitted work")
	}
	head := next.run(t, fields{"argv": []string{"git", "rev-parse", "HEAD"}}, true)
	e.finish(t, "blocked", "Replaced")
	s := p.returned(t, e.Session)
	if !strings.Contains(head, rev) || s.Changes[0].Revision != rev {
		t.Fatal("successor missing committed work", rev, head)
	}
}

func TestDeliveryFollowupCheckDispute(t *testing.T) {
	p := newDeliveryProject(t)
	stepReadoptWrite(t, filepath.Join(p.repo, "check"), "#!"+p.shell+"\nexit 9\n")
	p.git(t, "commit", "-qam", "Mandatory failure")
	p.base = p.git(t, "rev-parse", "HEAD")
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	r := p.next(t, "Reviewer", "candidate")
	r.finish(t, "accepted", "Investigated")
	p.returned(t, r.Session)
	follow := p.next(t, "Engineer", "mandatory check failed")
	follow.finish(t, "ready", "I dispute the check")
	s := p.returned(t, follow.Session)
	if s.Changes[0].Phase != "blocked" || len(s.Invocations) != 5 || len(s.Releases) != 0 {
		t.Fatal("unresolved check has no recipient", s.Changes[0].Phase, len(s.Invocations))
	}
	p.next(t, "Director", "unresolved assessment")
}

func TestDeliveryFollowupAssignment(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	e.act(
		t,
		"work",
		"delegate",
		fields{
			"id":    "patch",
			"title": "Render",
			"brief": "Write example",
			"owned": []string{"example"},
			"base":  p.base,
		},
	)
	i := p.next(t, "Implementer", "assignment")
	e.run(t, fields{"argv": []string{"sh", "-c", "echo partial >>list"}}, true)
	e.finish(t, "blocked", "Waiting on patch")
	if s := p.returned(t, e.Session); len(s.Invocations) != 3 {
		t.Fatal("unexpected escalation", s.Invocations[3].Cause)
	}
	i.commit(t, "echo sample >example")
	i.finish(t, "done", "Example written")
	next := p.next(t, "Engineer", "assignment returned")
	if !strings.Contains(next.Prompt, "uncommitted") || !strings.Contains(next.Prompt, e.Session) {
		t.Error("resumed Engineer missing uncommitted work")
	}
}

func TestDeliveryFollowupResume(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	rev := e.commit(t, `sed -i 's/:-null/-/' list`)
	p.control(t, "pause", "execution", "EXECUTION_INTENT_PAUSED")
	e.act(t, "hold", "wait", fields{"event": "resume", "detail": "Paused before submission"})
	e.finish(t, "blocked", "Waiting on resume")
	if s := p.returned(t, e.Session); len(s.Invocations) != 2 {
		t.Fatal("work during pause")
	}
	p.control(t, "resume", "execution", "EXECUTION_INTENT_ACTIVE")
	if s := p.inspect(t, 0).Design; len(s.Invocations) != 3 || s.Invocations[2].Base != rev {
		t.Fatal("lost paused work")
	}
	p.next(t, "Engineer", "resume")
}

func TestDeliveryFollowupReconsiderWait(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	p.accept(t)
	d := p.ship(t)
	d.act(t, "confirm", "wait", fields{"event": "phone", "detail": "Look at the phone"})
	r := d.act(
		t,
		"installed",
		"capture",
		fields{
			"release":     "fixed",
			"destination": p.target,
			"argv":        []string{p.target},
			"blueprints":  []string{"empty"},
		},
	)
	d.act(t, "delivered", "fulfill", fields{"releases": []string{"fixed"}, "observations": []string{r.Observation.Id},
		"explanation": "Installed CLI meets the examples", "accounted": []fields{
			{
				"subject": fields{
					"kind": "SUBJECT_KIND_WAIT",
					"id":   "phone",
				},
				"explanation": "The phone check turned out unnecessary",
			},
		},
	})
	if s := p.inspect(t, 0).Design; s.Delivered == nil || s.Waits[0].Satisfied {
		t.Fatal("invented a phone observation")
	}
}

func TestDeliveryFollowupPausedSubmission(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	rev := e.commit(t, `sed -i 's/:-null/-/' list`)
	p.control(t, "pause", "execution", "EXECUTION_INTENT_PAUSED")
	e.act(t, "submit", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	e.finish(t, "ready", "Committed")
	s := p.returned(t, e.Session)
	if len(s.Invocations) != 3 || s.Invocations[2].State != "queued" || s.Candidates[0].Revision != rev ||
		s.Candidates[0].RunningCheck != "" {
		t.Fatal("submission should queue work until resume", s.Invocations)
	}
	p.control(t, "resume", "execution", "EXECUTION_INTENT_ACTIVE")
	p.next(t, "Reviewer", "candidate")
}

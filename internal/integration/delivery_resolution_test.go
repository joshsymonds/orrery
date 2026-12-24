package integration_test

import (
	"path/filepath"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// A Reviewer experiments in its own scratch checkout, then gives a valid verdict.
func TestDeliveryResolutionVerdictAfterExperiment(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, script, status string }{
		{"edit-accepted", "echo 'echo experiment' >>list", "accepted"},
		{"edit-changes", "echo 'echo experiment' >>list", "changes_requested"},
		{"untracked-changes", "echo probe >probe.out", "changes_requested"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newDeliveryProject(t)
			daemon := p.startOrreryd(t, true)
			defer func() { wantExit(t, daemon.stop(t), 0) }()
			p.repair(t)
			r := p.next(t, "Reviewer", "candidate")
			r.run(t, fields{"argv": []string{"sh", "-c", tc.script}}, true)
			o := r.act(t, "probe", "capture", fields{"argv": []string{"./list", "1", "2"}}).Observation
			r.act(
				t,
				"f-probe",
				"finding",
				fields{"text": "list 1 2 drops its second argument", "observations": []string{o.Id}},
			)
			r.finish(t, tc.status, "Verdict reached after a local experiment")
			s := p.returned(t, r.Session)
			want := v1.Conclusion_CONCLUSION_CHANGES_REQUESTED
			if tc.status == "accepted" {
				want = v1.Conclusion_CONCLUSION_ACCEPTED
			}
			if s.Reviews[0].Conclusion != want || s.Invocations[2].Fault == "" || len(s.Reviews[0].Findings) != 1 {
				t.Fatal("lost verdict, experiment fault or finding", s.Reviews[0], s.Invocations[2])
			}
			if tc.status == "accepted" {
				p.next(t, "Shipper", "accepted")
				code, body := p.request(t, "Control", fields{
					"designId": "list", "operationId": "retry", "generation": 1, "retry": r.Session,
				})
				if code == 200 || len(p.inspect(t, 0).Design.Reviews) != 1 {
					t.Fatalf("scratch file reopened a decided Review: %d %s", code, body)
				}
			} else {
				p.next(t, "Engineer", "correction")
			}
		})
	}
}

func TestDeliveryResolutionProfileOnlyAmendment(t *testing.T) {
	p := newDeliveryProject(t)
	stepReadoptWrite(t, filepath.Join(p.root, "config", "orrery", "role-definitions.toml"),
		"[example-peer]\nharness = \"claude\"\n\n[example-other]\nharness = \"claude\"\n")
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	e.commit(t, `sed -i 's/:-null/-/' list`)
	amend := p.agreement()
	amend["operationId"], amend["expectedGeneration"] = "profile", "1"
	reviewProfile(t, amend, "example-other")
	code, body := p.request(t, "Agree", amend)
	if code != 200 {
		t.Fatal(body)
	}
	e.act(t, "note-1", "note", "context for a successor")
	e.act(t, "submit", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	e.finish(t, "ready", "Submitted")
	s := p.returned(t, e.Session)
	if s.Generation != 1 || len(s.Invocations) != 3 || s.Invocations[2].Profile != "example-other" {
		t.Fatal(s.Invocations)
	}
	p.next(t, "Reviewer", "candidate")
	p.until(t, func(s *v1.Design) bool { return len(s.Candidates[0].Checks) == 1 })
}

func TestDeliveryResolutionReviewerFailure(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"launch", "death"} {
		t.Run(mode, func(t *testing.T) {
			p := newDeliveryProject(t)
			daemon := p.startOrreryd(t, true)
			defer func() { wantExit(t, daemon.stop(t), 0) }()
			a := p.agreement()
			if mode == "launch" {
				reviewProfile(t, a, "example-undefined")
			}
			if code, body := p.request(t, "Agree", a); code != 200 {
				t.Fatal(body)
			}
			d := p.next(t, "Director", "agreement")
			d.act(t, "commission", "commission", fields{
				"id": "render", "objective": "Repair empty list", "blueprints": []string{"empty", "populated"},
				"owned": []string{"list", "example"},
			})
			d.finish(t, "done", "Commissioned")
			e := p.next(t, "Engineer", "commission")
			e.commit(t, `sed -i 's/:-null/-/' list`)
			e.act(t, "submit", "submit", fields{"id": "fixed", "changes": []string{"render"}})
			e.finish(t, "ready", "Fixed")
			if mode == "death" {
				r := p.next(t, "Reviewer", "candidate")
				r.send(t, fields{"die": true})
			}
			s := p.until(t, func(s *v1.Design) bool {
				for _, i := range s.Invocations {
					if i.Role == "Reviewer" && i.State == "ended" {
						return true
					}
				}
				return false
			})
			failed := s.Invocations[2]
			if len(s.Invocations) != 3 || s.Changes[0].Phase != "blocked" || len(s.Notices) == 0 ||
				s.Notices[0].Recipient != "owner" || s.Notices[0].Source != failed.Id {
				t.Fatal("review failure stranded", s.Notices, s.Invocations)
			}
			if mode == "launch" {
				fix := p.agreement()
				fix["operationId"] = "fix-profile"
				fix["expectedGeneration"] = 1
				if code, body := p.request(t, "Agree", fix); code != 200 {
					t.Fatal(body)
				}
			}
			p.control(t, "repeat", "retry", failed.Id)
			r := p.next(t, "Reviewer", "retry")
			r.finish(t, "accepted", "Reviewed same commit")
			p.next(t, "Shipper", "accepted")
		})
	}
}

func TestDeliveryResolutionPauseDecisions(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	e.act(t, "finding", "finding", fields{"text": "possible defect"})
	p.control(t, "pause", "execution", "EXECUTION_INTENT_PAUSED")
	e.act(t, "resolve", "resolve", fields{"finding": "finding", "explanation": "Expected behavior"})
	e.act(t, "q", "ask", fields{"event": "scope", "detail": "Does whitespace matter?"})
	s := p.inspect(t, 0).Design
	if len(s.Findings[0].Dispositions) != 1 || len(s.Invocations) != 3 || s.Invocations[2].State != "queued" {
		t.Fatal(s.Invocations)
	}
	p.control(t, "resume", "execution", "EXECUTION_INTENT_ACTIVE")
	p.next(t, "Director", "question")
}

func reviewProfile(t *testing.T, agreement fields, profile string) {
	t.Helper()
	profiles, ok := agreement["profiles"].(map[string]string)
	if !ok {
		t.Fatal("missing agreement profiles")
	}
	profiles["Reviewer"] = profile
}

func TestDeliveryResolutionRestartBoundaries(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	restart := func() {
		killOrreryd(t, daemon)
		daemon = p.startOrreryd(t, true)
	}
	e := p.direct(t, "")
	rev := e.commit(t, `sed -i 's/:-null/-/' list`)
	e.act(t, "submit", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	restart()
	e.act(t, "retained", "note", "Same execution after restart")
	e.finish(t, "ready", "Repaired")
	r := p.next(t, "Reviewer", "candidate")
	r.finish(t, "accepted", "Both cases work")
	restart()
	sh := p.next(t, "Shipper", "accepted")
	receipt := sh.act(t, "install", "publish", p.target)
	restart()
	replay := sh.act(t, "install", "publish", p.target)
	if !receipt.GetEffect().GetConfirmed() || !replay.GetEffect().GetConfirmed() || receipt.Version != replay.Version {
		t.Fatal("publication receipt changed", receipt, replay)
	}
	sh.finish(t, "released", "Installed")
	s := p.fulfill(t, p.next(t, "Director", "released"))
	if len(s.Invocations) != 5 || len(s.Releases[0].Attempts) != 1 || len(s.Candidates[0].Checks) != 1 ||
		s.Candidates[0].Revision != rev {
		t.Fatal("repeated work or changed subject", s.Invocations)
	}
	wantExit(t, daemon.stop(t), 0)
}

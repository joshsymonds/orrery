package integration_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/holdertest"
)

func (p *deliveryProject) control(t *testing.T, id, action string, value any) {
	t.Helper()
	code, body := p.request(
		t,
		"Control",
		fields{"designId": "list", "operationId": id, "generation": "1", action: value},
	)
	if code != 200 {
		t.Fatalf("%s got %d %s", action, code, body)
	}
}

func TestDeliveryJ3(t *testing.T) {
	p := newDeliveryProject(t)
	stepReadoptWrite(t, filepath.Join(p.repo, "list"), "#!"+p.shell+"\necho \"[$1]\"\n")
	p.git(t, "commit", "-qam", "Already repaired")
	revision := p.git(t, "rev-parse", "HEAD")
	daemon := p.startOrreryd(t, true)
	e := p.direct(t, revision)
	e.act(t, "comparison", "capture", fields{"argv": []string{"./list"}, "revision": p.base})
	e.example(t, "existing", []string{"./list"}, 0, "[]")
	e.act(t, "submit", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	e.finish(t, "ready", "Retrospective comparison")
	p.accept(t)
	s := p.fulfill(t, p.ship(t))
	if s.Candidates[0].Revision != revision || s.Observations[0].Revision != p.base ||
		!strings.Contains(s.Observations[0].Origin, "retrospective") {
		t.Fatal(s)
	}
	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ4(t *testing.T) {
	t.Parallel()
	for _, status := range []string{"done", "blocked", "death", "malformed"} {
		t.Run(status, func(t *testing.T) {
			p := newDeliveryProject(t)
			daemon := p.startOrreryd(t, true)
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
			rev := i.commit(t, "echo sample >example")
			if status == "blocked" {
				i.run(t, fields{"argv": []string{"sh", "-c", "echo partial >>example"}}, true)
			}
			i.act(t, "discovery", "observe", fields{"text": "Uncertain selector"})
			switch status {
			case "death":
				i.send(t, fields{"die": true})
			case "malformed":
				i.send(t, fields{"return": fields{"status": "other"}})
				retry := p.next(t, "", "summary")
				retry.send(t, fields{"return": fields{"status": "other"}})
			default:
				i.finish(t, status, "Done. Is it sufficient?")
			}
			s := p.until(t, func(s *v1.Design) bool { return len(s.Notices) > 0 })
			if status == "blocked" {
				e.notice(t, "patch", "uncommitted", i.Session)
			} else {
				e.notice(t, "patch")
			}
			if status == "done" || status == "blocked" {
				_, body := p.request(t, "Inspect", fields{"designId": "list", "part": "work", "id": "patch"})
				if !strings.Contains(body, "ASSIGNMENT_OUTCOME_"+strings.ToUpper(status)) {
					t.Errorf("missing typed assignment outcome in %s", body)
				}
			}
			e.act(
				t,
				"use",
				"assess",
				fields{"assignment": "patch", "explanation": "Keep the example for investigation"},
			)
			if got := p.inspect(t, 0).Design.Assignments[0].Disposition; got != "Keep the example for investigation" {
				t.Fatal(got)
			}
			if status == "blocked" {
				e.act(t, "reassess", "assess", fields{"assignment": "patch", "explanation": "Use the retained commit"})
				_, history := p.request(t, "Inspect", fields{"designId": "list", "part": "history", "id": "use"})
				if !strings.Contains(history, "Keep the example for investigation") {
					t.Error("prior assessment lost", history)
				}
				if data, err := os.ReadFile(
					filepath.Join(i.Cwd, "example"),
				); err != nil ||
					!strings.Contains(string(data), "partial") {
					t.Error("uncommitted work lost")
				}
			}
			if len(s.Observations) != 1 || len(s.Assignments) != 1 || s.Assignments[0].Revision != rev ||
				s.Notices[0].Recipient != e.Session {
				t.Fatal(s)
			}
			for _, v := range s.Invocations {
				if v.Id == i.Session {
					if status == "done" || status == "blocked" {
						if v.Status != status || v.Summary != "Done. Is it sufficient?" {
							t.Fatal(v)
						}
					} else if v.Status != "" || v.Fault == "" {
						t.Fatal(v)
					}
				}
			}
			wantExit(t, daemon.stop(t), 0)
		})
	}
}

func TestDeliveryJ5(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	e := p.direct(t, "")
	empty := e.example(t, "zero", []string{"echo", "0 cases selected"}, 0, "0 cases selected")
	actual := e.example(t, "measure", []string{"./list"}, 0, "[null]")
	e.act(t, "gap", "finding", fields{"text": "Empty selection hid null", "observations": []string{empty, actual}})
	s := p.inspect(t, 0).Design
	if len(s.Findings) != 1 || len(s.Invocations) != 2 || len(s.Findings[0].Evidence.Observations) != 2 {
		t.Fatal(s)
	}
	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ6(t *testing.T) {
	t.Parallel()
	for _, verdict := range []string{"accepted", "inconclusive"} {
		t.Run(verdict, func(t *testing.T) {
			p := newDeliveryProject(t)
			if verdict == "accepted" {
				stepReadoptWrite(t, filepath.Join(p.repo, "check"), "#!"+p.shell+"\nexit 9\n")
				p.git(t, "commit", "-qam", "Mandatory failure")
				p.base = p.git(t, "rev-parse", "HEAD")
			}
			daemon := p.startOrreryd(t, true)
			p.repair(t)
			p.next(t, "Reviewer", "candidate").finish(t, verdict, "Investigated")
			s := p.until(t, func(s *v1.Design) bool {
				return len(s.Reviews) > 0 && s.Reviews[0].Conclusion != 0 && len(s.Candidates[0].Checks) > 0
			})
			if len(s.Releases) != 0 || len(s.Notices) == 0 {
				t.Fatal(s)
			}
			if _, err := os.Stat(p.target); !os.IsNotExist(err) {
				t.Fatal("published without both prerequisites")
			}
			recipient := s.Notices[0].Recipient
			for _, i := range s.Invocations {
				if i.Id == recipient && i.State == "ended" {
					t.Fatalf("notice for %s was left on ended %s", s.Notices[0].Cause, i.Role)
				}
			}
			follow := p.next(t, "Engineer", s.Notices[0].Cause)
			if follow.Session != recipient || !strings.Contains(follow.Prompt, s.Notices[0].Id) {
				t.Fatal("missing notice in handoff")
			}
			follow.finish(t, "blocked", "Need investigation")
			decision := p.next(t, "Director", "Engineer blocked")
			decision.finish(t, "done", "Discussed check and Review with owner")
			p.returned(t, decision.Session)
			if verdict == "inconclusive" {
				p.control(t, "again", "retry", s.Reviews[0].Execution)
				r := p.next(t, "Reviewer", "retry")
				s = p.inspect(t, 0).Design
				if len(s.Reviews) != 2 || s.Reviews[1].Execution != r.Session || len(s.Candidates[0].Checks) != 1 {
					t.Fatal(s)
				}
				r.finish(t, "accepted", "Investigated missing detail")
				p.next(t, "Shipper", "accepted")
			}
			wantExit(t, daemon.stop(t), 0)
		})
	}
}

func TestDeliveryJ7(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	p.repair(t)
	reviewer := p.next(t, "Reviewer", "candidate")
	amend := p.agreement()
	amend["operationId"] = "amend"
	amend["expectedGeneration"] = "1"
	amend["intent"] = "Render arrays and preserve Unicode"
	if code, body := p.request(t, "Agree", amend); code != 200 {
		t.Fatal(body)
	}
	reviewer.finish(t, "accepted", "First revision only")
	p.next(t, "Director", "amend")
	s := p.until(t, func(s *v1.Design) bool {
		for _, i := range s.Invocations {
			if i.Id == reviewer.Session {
				return i.State == "ended"
			}
		}
		return false
	})
	if s.Reviews[0].Conclusion != v1.Conclusion_CONCLUSION_ACCEPTED {
		t.Error("lost historical verdict")
	}
	if s.Generation != 2 || len(s.Agreements) != 2 || len(s.Releases) != 0 || s.Candidates[0].Generation != 1 {
		t.Fatal(s)
	}
	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ8(t *testing.T) {
	p := newDeliveryProject(t)
	scope := holdertest.FakeScope(t)
	p.env = append(p.env, "FAKE_SYSTEMD_RUN_ARGS="+filepath.Join(p.root, "scope"))
	p.nodeClock = newClockDriver(t)
	daemon := p.startOrreryd(t, true, "--holder-scope", scope)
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
	e.act(t, "handoff", "note", "The populated example already works. Keep its comparison.")
	p.control(t, "replace", "replaceEngineer", "render")
	successor := p.next(t, "Engineer", "replacement")
	if !strings.Contains(successor.Prompt, "The populated example already works") {
		t.Error("successor missing Engineer note")
	}
	for _, peer := range []*deliveryPeer{e, successor, i} {
		t.Cleanup(func() { clearHolder(t, filepath.Join(filepath.Dir(p.dbPath), "holders", peer.Session)) })
	}
	e.run(
		t,
		fields{
			"tool":  "delivery_act",
			"input": fields{"designId": "list", "operationId": "late", "generation": 1, "note": "late decision"},
		},
		false,
	)
	e.finish(t, "blocked", "Replaced")
	p.control(t, "pause", "execution", "EXECUTION_INTENT_PAUSED")
	rev := i.commit(t, "echo sample >example")
	i.finish(t, "done", "Example retained")
	s := p.until(t, func(s *v1.Design) bool { return len(s.Notices) > 0 })
	if s.Notices[0].DeliveredTo != "" {
		t.Fatal("notice sent during pause")
	}
	killOrreryd(t, daemon)
	daemon = p.startOrreryd(t, true, "--holder-scope", scope)
	p.control(t, "resume", "execution", "EXECUTION_INTENT_ACTIVE")
	successor.notice(t, "patch")
	successor.act(t, "seen", "acknowledge", s.Notices[0].Id)
	s = p.inspect(t, 0).Design
	if len(s.Notices) != 1 || !s.Notices[0].Acknowledged || s.Notices[0].DeliveredTo != successor.Session {
		t.Fatal(s)
	}
	successor.finish(t, "blocked", "Need device")
	if s.Changes[0].Engineer != successor.Session || s.Notices[0].Recipient != successor.Session ||
		s.Assignments[0].Revision != rev {
		t.Fatal(s)
	}
	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ9(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	e := p.direct(t, "")
	signal := fields{"event": "device-ready", "detail": "phone"}
	p.control(t, "early", "signal", signal)
	if answer := e.act(t, "device", "wait", signal).Answer; answer.GetDetail() != "phone" {
		t.Fatal("expected immediate answer", answer)
	}
	// The inline answer already enabled progress. Wait for another
	// attachment and race that event against the end of this turn.
	e.act(t, "reconnect", "wait", signal)
	p.control(t, "hold", "execution", "EXECUTION_INTENT_PAUSED")
	p.control(t, "reconnected", "signal", signal)
	e.finish(t, "blocked", "Await phone")
	p.returned(t, e.Session)
	p.control(t, "unpause", "execution", "EXECUTION_INTENT_ACTIVE")
	next := p.next(t, "Engineer", "device-ready")
	if next.Session == e.Session {
		t.Fatal("expected a new Engineer after the old one ended")
	}
	p.control(t, "early", "signal", signal)
	s := p.inspect(t, 0).Design
	next.act(t, "another-device", "wait", signal)
	next.finish(t, "blocked", "Next device")
	later := p.until(t, func(s *v1.Design) bool {
		for _, i := range s.Invocations {
			if i.Id == next.Session {
				return i.State == "ended"
			}
		}
		return false
	})
	if len(later.Invocations) != 3 || later.Waits[2].Satisfied {
		t.Fatal("old signal woke a later wait")
	}
	p.control(t, "second", "signal", signal)
	p.next(t, "Engineer", "device-ready")
	if len(s.Invocations) != 3 || len(s.Waits) != 2 || !s.Waits[0].Satisfied || !s.Waits[1].Satisfied {
		t.Fatal(s)
	}
	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ11(t *testing.T) {
	p := newDeliveryProject(t)
	second := p.target + "-second"
	p.extra = second
	daemon := p.startOrreryd(t, true)
	p.repair(t)
	p.accept(t)
	sh := p.next(t, "Shipper", "accepted")
	sh.send(
		t,
		fields{
			"tool":  "delivery_act",
			"lose":  true,
			"input": fields{"generation": 1, "operationId": "first", "designId": "list", "publish": p.target},
		},
	)
	var reply fields
	if err := sh.in.Decode(&reply); err == nil {
		t.Fatalf("lost publication reply delivered %v", reply)
	}
	first, err := os.Stat(p.target)
	if err != nil || p.inspect(t, 0).Design.Releases[0].Released {
		t.Fatalf("partial effect: %v", err)
	}

	p.until(t, func(s *v1.Design) bool {
		for _, i := range s.Invocations {
			if i.Id == sh.Session {
				return i.Fault != ""
			}
		}
		return false
	})
	wantExit(t, daemon.stop(t), 0)
	daemon = p.startOrreryd(t, true)
	p.control(t, "recover", "retry", sh.Session)
	next := p.next(t, "Shipper", "retry")
	next.act(t, "inspect-first", "publish", p.target)
	next.act(t, "remaining", "publish", second)
	next.finish(t, "released", "Confirmed both")
	p.next(t, "Director", "released")
	again, err := os.Stat(p.target)
	if err != nil || !os.SameFile(first, again) {
		t.Fatal("repeated first installation")
	}
	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ12(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	p.repair(t)
	p.accept(t)
	d := p.ship(t)
	d.act(t, "missing", "wait", fields{"event": "phone", "detail": "missing observation"})
	d.finish(t, "done", "Device outstanding")
	p.control(t, "phone", "signal", fields{"event": "phone", "detail": "owner saw null"})
	d = p.next(t, "Director", "phone")
	obs := d.act(t, "contrary", "observe", fields{"text": "Owner saw null on phone", "blueprints": []string{"empty"}})
	replay := d.act(
		t,
		"replay-phone",
		"capture",
		fields{"release": "fixed", "destination": p.target, "argv": []string{p.target, "null"}},
	)
	if strings.TrimSpace(replay.Observation.Evidence.Text) != "[null]" {
		t.Fatal(replay)
	}
	finding := d.act(
		t,
		"gap",
		"finding",
		fields{"text": "Device behavior differs", "observations": []string{obs.Id, replay.Id}},
	)
	d.act(t, "correct", "correct", fields{"change": "render", "finding": finding.Id})
	d.finish(t, "done", "Referred device discrepancy")
	e := p.next(t, "Engineer", "correction")
	if p.inspect(t, 0).Design.Delivered != nil {
		t.Fatal("unresolved device gap closed")
	}
	e.example(t, "reproduce", []string{"./list", "null"}, 0, "[null]")
	e.commit(t, `sed -i '2i if [ "$1" = null ]; then set --; fi' list`)
	proof := e.example(t, "device-fix", []string{"./list", "null"}, 0, "[]")
	e.act(t, "submit-device", "submit", fields{"id": "device", "changes": []string{"render"}})
	e.finish(t, "ready", "Exercise null sentinel")
	reviewer := p.next(t, "Reviewer", "candidate")
	reviewer.example(t, "device-review", []string{"./list", "null"}, 0, "[]")
	reviewer.finish(t, "accepted", "Device replay passed")
	shipper := p.next(t, "Shipper", "accepted")
	shipper.act(t, "publish-device", "publish", p.target)
	shipper.finish(t, "released", "Installed correction")
	d = p.next(t, "Director", "released")
	live := d.act(
		t,
		"live",
		"capture",
		fields{"release": "device", "destination": p.target, "argv": []string{p.target, "null"}},
	)
	if strings.TrimSpace(live.Observation.Evidence.Text) != "[]" {
		t.Fatal(live)
	}
	d.run(
		t,
		fields{
			"tool": "delivery_act",
			"input": fields{
				"designId":    "list",
				"operationId": "before-resolution",
				"generation":  1,
				"fulfill": fields{
					"releases":     []string{"device"},
					"observations": []string{live.Id},
					"explanation":  "Finding is still pending",
				},
			},
		},
		false,
	)
	d.act(
		t,
		"fixed-device",
		"resolve",
		fields{
			"finding":      finding.Id,
			"explanation":  "Handle the device null sentinel",
			"observations": []string{proof},
		},
	)
	d.act(
		t,
		"delivered",
		"fulfill",
		fields{
			"releases":     []string{"device"},
			"observations": []string{live.Id},
			"explanation":  "Rechecked corrected installation",
		},
	)
	d.finish(t, "done", "Fulfilled")
	s := p.until(t, func(s *v1.Design) bool {
		return s.Delivered != nil && s.Invocations[len(s.Invocations)-1].Status == "done"
	})
	if len(s.Releases) != 2 || len(s.Changes) != 1 {
		t.Fatal(s)
	}
	code, _ := p.request(
		t,
		"Control",
		fields{
			"designId":    "list",
			"generation":  1,
			"operationId": "regression",
			"signal":      fields{"event": "phone", "detail": "new regression"},
		},
	)
	if code == 200 || len(p.inspect(t, 0).Design.Invocations) != len(s.Invocations) {
		t.Fatal("regression reopened closed mandate")
	}
	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ10Authority(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	agreement := p.agreement()
	agreement["authorizeWork"] = false
	agreement["destinations"] = []string{}
	if code, body := p.request(t, "Agree", agreement); code != 200 {
		t.Fatal(body)
	}
	if s := p.inspect(t, 0).Design; len(s.Invocations) != 0 {
		t.Fatal(s)
	}
	if code, body := p.request(
		t,
		"Control",
		fields{"designId": "list", "operationId": "start", "generation": "1", "execution": "EXECUTION_INTENT_ACTIVE"},
	); code != 403 {
		t.Fatalf("execution without permission: %d %s", code, body)
	}
	grant := p.agreement()
	grant["expectedGeneration"] = "1"
	grant["operationId"] = "grant"
	if code, body := p.request(t, "Agree", grant); code != 200 {
		t.Fatal(body)
	}
	d := p.next(t, "Director", "amend")
	d.generation = 2
	change := fields{"id": "render", "objective": "Render", "blueprints": []string{"empty"}, "owned": []string{"list"}}
	first := d.act(t, "start-render", "commission", change)
	again := d.act(t, "start-render", "commission", change)
	if first.Id != again.Id || first.Version != again.Version {
		t.Fatalf("duplicate start %v %v", first, again)
	}
	e := p.next(t, "Engineer", "commission")
	e.generation = 2
	for name, action := range map[string]any{
		"delegate":   fields{"id": "other", "title": "bad", "brief": "out of scope", "owned": []string{"check"}},
		"commission": change,
		"capture":    fields{"argv": []string{"./list"}, "blueprints": []string{"missing"}},
		"publish":    p.target,
		"fulfill":    fields{"explanation": "Self-accept"},
	} {
		reason := e.run(
			t,
			fields{
				"tool":  "delivery_act",
				"input": fields{"designId": "list", "operationId": "bad-" + name, "generation": 2, name: action},
			},
			false,
		)
		if reason == "" {
			t.Fatal("silent refusal")
		}
	}
	for _, intent := range []string{"PAUSED", "WITHDRAWN"} {
		if code, body := p.request(
			t,
			"Control",
			fields{
				"designId":    "list",
				"operationId": intent,
				"generation":  "2",
				"execution":   "EXECUTION_INTENT_" + intent,
			},
		); code != 200 {
			t.Fatal(body)
		}
		if intent == "WITHDRAWN" {
			if ended := p.returned(t, e.Session); ended.Invocations[1].Fault == "" {
				t.Fatal("withdrawn execution continued")
			}
			continue
		}
		e.run(
			t,
			fields{
				"tool": "delivery_act",
				"input": fields{
					"designId":    "list",
					"operationId": "denied-" + intent,
					"generation":  2,
					"delegate":    fields{"id": "patch", "title": "List", "brief": "render", "owned": []string{"list"}},
				},
			},
			false,
		)
	}
	s := p.inspect(t, 0).Design
	if len(s.Invocations) != 2 || len(s.Changes) != 1 || len(s.Assignments) != 0 ||
		s.Execution != v1.ExecutionIntent_EXECUTION_INTENT_WITHDRAWN {
		t.Fatal(s)
	}
	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ7NewBase(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	first := p.repair(t)
	p.accept(t)
	old := p.next(t, "Shipper", "accepted")
	stepReadoptWrite(t, filepath.Join(p.repo, "version"), "2")
	p.git(t, "add", "version")
	p.git(t, "commit", "-qm", "New base")
	p.base = p.git(t, "rev-parse", "HEAD")
	a := p.agreement()
	a["operationId"] = "rebase"
	a["expectedGeneration"] = 1
	if code, body := p.request(t, "Agree", a); code != 200 {
		t.Fatal(body)
	}
	old.run(
		t,
		fields{
			"tool":  "delivery_act",
			"input": fields{"generation": 1, "operationId": "stale", "designId": "list", "publish": p.target},
		},
		false,
	)
	old.finish(t, "blocked", "Superseded")
	d := p.next(t, "Director", "amend")
	d.generation = 2
	d.act(
		t,
		"reassess",
		"commission",
		fields{
			"id":         "render",
			"objective":  "Adapt render",
			"blueprints": []string{"empty"},
			"owned":      []string{"list", "example"},
		},
	)
	d.finish(t, "done", "Reassess render")
	_, history := p.request(t, "Inspect", fields{"designId": "list", "part": "history", "id": "commission"})
	if !strings.Contains(history, "Repair empty list") {
		t.Error("earlier objective lost", history)
	}
	e := p.next(t, "Engineer", "commission")
	e.generation = 2
	if head := e.run(t, fields{"argv": []string{"git", "rev-parse", "HEAD"}}, true); head != p.base {
		t.Fatalf("Engineer started at %s instead of new base %s", head, p.base)
	}
	e.run(
		t,
		fields{
			"argv": []string{
				"git",
				"-c",
				"user.name=Example",
				"-c",
				"user.email=test@example.test",
				"cherry-pick",
				first,
			},
		},
		true,
	)
	e.act(t, "updated", "submit", fields{"id": "second", "changes": []string{"render"}})
	e.finish(t, "ready", "Reapplied")
	r := p.next(t, "Reviewer", "candidate")
	s := p.inspect(t, 0).Design
	if len(s.Reviews) != 2 || s.Reviews[1].Execution != r.Session || s.Reviews[1].Generation != 2 ||
		s.Reviews[1].Conclusion != 0 ||
		s.Candidates[1].Previous != "fixed" {
		t.Fatal(s)
	}
	if _, err := os.Stat(p.target); !os.IsNotExist(err) {
		t.Fatal("published stale approval")
	}
	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ11Unconfirmed(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	p.repair(t)
	p.accept(t)
	sh := p.next(t, "Shipper", "accepted")
	if err := os.Mkdir(p.target, 0o700); err != nil {
		t.Fatal(err)
	}
	attempt := sh.act(t, "try", "publish", p.target)
	if attempt.Effect == nil || attempt.Effect.Confirmed || attempt.Effect.Uncertainty == "" {
		t.Fatal(attempt)
	}
	sh.finish(t, "released", "I think it worked")
	s := p.until(t, func(s *v1.Design) bool { return s.Invocations[len(s.Invocations)-1].State == "ended" })
	if s.Releases[0].Released || s.Delivered != nil || len(s.Notices) == 0 {
		t.Fatal(s)
	}
	if err := os.Remove(p.target); err != nil {
		t.Fatal(err)
	}
	p.control(t, "reconcile", "retry", sh.Session)
	next := p.next(t, "Shipper", "retry")
	code, _ := p.request(
		t,
		"Control",
		fields{"designId": "list", "operationId": "again", "generation": 1, "retry": sh.Session},
	)
	if code == 200 {
		t.Fatal("retry replaced an active Shipper")
	}
	next.act(t, "recovered", "publish", p.target)
	next.finish(t, "released", "Confirmed")
	p.next(t, "Director", "released")
	s = p.inspect(t, 0).Design
	if !s.Releases[0].Released || len(s.Releases[0].Attempts) != 2 || s.Releases[0].Attempts[0].Uncertainty == "" {
		t.Fatal(s)
	}
	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ6CheckIdentity(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	e := p.direct(t, "")
	// This command passes on the exact commit which fails the mandatory check.
	prior := e.example(t, "check-broken-0", []string{"./list", "3"}, 0, "[3]")
	e.act(t, "submit", "submit", fields{"id": "broken", "changes": []string{"render"}})
	e.finish(t, "ready", "Control passes")
	p.next(t, "Reviewer", "candidate").finish(t, "accepted", "Control passes")
	s := p.until(t, func(s *v1.Design) bool {
		return len(s.Reviews) > 0 && s.Reviews[0].Conclusion != 0 && len(s.Candidates[0].Checks) == 1
	})
	if s.Candidates[0].Checks[0] == prior || len(s.Releases) != 0 {
		t.Fatalf("unrelated green observation used for failing check %v", s.Candidates[0])
	}
	wantExit(t, daemon.stop(t), 0)
}

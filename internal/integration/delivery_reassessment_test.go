package integration_test

import (
	"os"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestDeliveryReduceChecks(t *testing.T)      { reduceChecks(t, false) }
func TestDeliveryRemoveFailedCheck(t *testing.T) { reduceChecks(t, true) }

func reduceChecks(t *testing.T, failed bool) {
	t.Helper()
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	original := p.agreement()
	second := "test -x ./list"
	if failed {
		second = "test -x ./obsolete"
	}
	original["checks"] = []string{"./check", second}
	if code, b := p.request(t, "Agree", original); code != 200 {
		t.Fatal(b)
	}
	d := p.next(t, "Director", "agreement")
	d.act(t, "work", "commission", orderedChange("render", "list"))
	d.send(t, fields{"prose": "Commissioned"})
	e := p.next(t, "Engineer", "commission")
	rev := e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "sub", "submit", fields{"id": "fixed"})
	e.finish(t, "ready", "Ready")
	p.accept(t)
	if failed {
		e = p.next(t, "Engineer", "mandatory check failed")
		p.until(t, func(s *v1.Design) bool { return s.Reviews[0].Conclusion != 0 })
	} else {
		d = p.next(t, "Director", "accepted")
		d.send(t, fields{"prose": "Awaiting owner feedback"})
		p.returned(t, d.Session)
	}
	a := p.agreement()

	a["operationId"] = "drop-check"
	a["expectedGeneration"] = 1
	if code, b := p.request(t, "Agree", a); code != 200 {
		t.Fatal(b)
	}
	d = p.next(t, "Director", "amendment")
	if failed {
		e.finish(t, "blocked", "Obsolete check removed by owner")
		p.returned(t, e.Session)
	}
	d.generation = 2
	d.act(t, "keep", "retain", fields{
		"subject":     fields{"kind": "SUBJECT_KIND_CANDIDATE", "id": "fixed"},
		"explanation": "Only the second check was removed.",
	})
	if got := p.inspect(t, 0).Design.Changes[0].Phase; got != "accepted" {
		t.Errorf("retained phase %q, want accepted", got)
	}
	d.act(t, "deliver", "fulfill", fields{"explanation": "The accepted repair meets the agreement"})
	state := p.inspect(t, 0).Design
	if state.Delivered == nil || len(state.Reviews) != 1 || checkStarts(state) != 2 ||
		state.Candidates[0].Revision != rev {
		t.Fatal("repeated assessment on removal of an obligation", state.Reviews)
	}
}

func TestDeliveryAmendCorrection(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	r := p.next(t, "Reviewer", "candidate")
	r.finish(t, "changes_requested", "Handle two arguments")
	e := p.next(t, "Engineer", "correction")
	e.run(t, fields{"argv": []string{"sh", "-ec", `sed -i '2i if [ "$#" -eq 2 ]; then echo "[$1,$2]"; exit; fi' list
 git -c user.name=Example -c user.email=writer@example.test commit -qam corrected --amend`}}, true)
	e.example(t, "corrected", []string{"./list", "1", "2"}, 0, "[1,2]")
	e.act(t, "offer", "submit", fields{"id": "amended"})
	e.finish(t, "ready", "Corrected both arguments in the original commit")
	if s := p.returned(t, e.Session); len(s.Reviews) != 2 {
		t.Fatal(s.Invocations)
	}
	p.next(t, "Reviewer", "candidate")
	s := p.until(t, func(s *v1.Design) bool { return len(s.Candidates[1].Checks) == 1 })
	if len(s.Reviews) != 2 || s.Candidates[1].Revision != s.Invocations[3].Revision {
		t.Fatal(s.Invocations)
	}
}

func TestDeliveryAwaitOwnAcceptance(t *testing.T) {
	p, d := routingSetup(t)
	d.act(t, "work", "commission", orderedChange("render", "list"))
	d.send(t, fields{"prose": "Deliver once accepted"})
	p.returned(t, d.Session)
	e := p.next(t, "Engineer", "commission")
	e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "sub", "submit", fields{"id": "fixed"})
	e.act(
		t,
		"w",
		"wait",
		fields{
			"change":            "render",
			"requireAcceptance": true,
			"event":             "reviewed",
			"detail":            "Verify final acceptance before handing back",
		},
	)
	e.finish(t, "ready", "Ready for Review")
	p.accept(t)
	next := p.next(t, "Engineer", "reviewed")
	next.finish(t, "ready", "Confirmed accepted, nothing else remains")
	s := p.returned(t, next.Session)
	if len(s.Invocations) != 5 {
		t.Fatal("expected one actionable Director return", s.Invocations)
	}
	d = p.next(t, "Director", "accepted")
	d.act(t, "finish", "fulfill", fields{"explanation": "Acceptance fulfills the Design"})
}

func TestDeliveryAcceptanceRetry(t *testing.T) { acceptanceRetry(t, false) }
func TestDeliveryRetainRetry(t *testing.T)     { acceptanceRetry(t, true) }

func acceptanceRetry(t *testing.T, amend bool) {
	t.Helper()
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	a := p.agreement()
	a["checks"] = []string{"test -e " + p.root + "/available"}
	if code, b := p.request(t, "Agree", a); code != 200 {
		t.Fatal(b)
	}
	d := p.next(t, "Director", "agreement")
	d.act(t, "work", "commission", orderedChange("render", "list"))
	d.send(t, fields{"prose": "Deliver once accepted"})
	p.returned(t, d.Session)
	e := p.next(t, "Engineer", "commission")
	e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "sub", "submit", fields{"id": "fixed"})
	e.finish(t, "ready", "Ready for Review")
	p.accept(t)
	next := p.next(t, "Engineer", "mandatory check failed")
	p.until(t, func(s *v1.Design) bool { return s.Reviews[0].Conclusion != 0 })
	if err := os.WriteFile(p.root+"/available", []byte("now available"), 0600); err != nil {
		t.Fatal(err)
	}
	if amend {
		a["operationId"], a["expectedGeneration"], a["constraints"] = "amend", 1, "Leave README alone"
		if code, b := p.request(t, "Agree", a); code != 200 {
			t.Fatal(b)
		}
		next.finish(t, "blocked", "Test resource was offline")
		p.returned(t, next.Session)
		d = p.next(t, "Director", "amendment")
		d.generation = 2
		d.act(
			t,
			"keep",
			"retain",
			fields{
				"subject":     fields{"kind": "SUBJECT_KIND_CANDIDATE", "id": "fixed"},
				"explanation": "README unchanged. Same Review applies.",
			},
		)
		decision := fields{"explanation": "Repair independently accepted"}
		d.run(
			t,
			fields{
				"tool":  "delivery_act",
				"input": fields{"designId": "list", "generation": 2, "operationId": "early", "fulfill": decision},
			},
			false,
		)
		d.act(t, "retry", "retryCheck", "check/fixed/0")
		state := p.until(t, func(s *v1.Design) bool { return s.Changes[0].Phase == "accepted" })
		if len(state.Invocations) != 5 || len(state.Reviews) != 1 || checkStarts(state) != 2 ||
			observed(t, state, "check/fixed/0").GetExitCode() == 0 {
			t.Fatal(state.Invocations)
		}
		d.act(t, "finish", "fulfill", decision)
		return
	}
	next.act(t, "redo", "retryCheck", "check/fixed/0")
	p.until(t, func(s *v1.Design) bool { return s.Changes[0].Phase == "accepted" })
	if s := p.inspect(t, 0).Design; len(s.Invocations) != 4 {
		t.Error("premature fulfillment turn", s.Invocations)
	}
	next.finish(t, "ready", "Check retry passed")
	s := p.returned(t, next.Session)
	if len(s.Invocations) != 5 {
		t.Fatal("expected one actionable Director return", s.Invocations)
	}
	d = p.next(t, "Director", "accepted")
	d.act(t, "finish", "fulfill", fields{"explanation": "Acceptance fulfills the Design"})
}

func TestDeliveryPausedAmendment(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.direct(t, "")
	p.control(t, "pause", "execution", "EXECUTION_INTENT_PAUSED")
	a := p.agreement()
	a["expectedGeneration"], a["operationId"], a["constraints"] = 1, "amend", "Preserve POSIX compatibility"
	if code, b := p.request(t, "Agree", a); code != 200 {
		t.Fatal(b)
	}
	p.resumeAmendment(t)
}

func (p *deliveryProject) resumeAmendment(t *testing.T) *deliveryPeer {
	t.Helper()
	s := p.inspect(t, 0).Design
	if s.Execution != v1.ExecutionIntent_EXECUTION_INTENT_PAUSED || s.Generation != 2 ||
		s.Invocations[len(s.Invocations)-1].State != "queued" {
		t.Fatal("amendment overrode pause", s.Execution, s.Invocations)
	}
	if code, b := p.request(
		t,
		"Control",
		fields{"operationId": "resume", "designId": "list", "generation": 2, "execution": "EXECUTION_INTENT_ACTIVE"},
	); code != 200 {
		t.Fatal(b)
	}
	return p.next(t, "Director", "amendment")
}

func TestDeliveryEngineerLaunch(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	a := p.agreement()
	profiles, ok := a["profiles"].(map[string]string)
	if !ok {
		t.Fatal("missing profiles")
	}
	profiles["Engineer"] = "example-undefined"
	if code, b := p.request(t, "Agree", a); code != 200 {
		t.Fatal(b)
	}
	d := p.next(t, "Director", "agreement")
	d.act(t, "work", "commission", orderedChange("render", "list"))
	d.finish(t, "done", "Commissioned")
	s := p.returned(t, d.Session)
	failed := s.Changes[0].Engineer
	s = p.returned(t, failed)
	if len(s.Invocations) != 2 || len(s.Notices) != 1 || s.Notices[0].Recipient != "owner" ||
		s.Notices[0].Source != failed {
		t.Fatal("missing launch remedy for owner", s.Notices, s.Invocations)
	}
	a = p.agreement()
	a["expectedGeneration"], a["operationId"] = 1, "profile"
	if code, b := p.request(t, "Agree", a); code != 200 {
		t.Fatal(b)
	}
	p.control(t, "recover", "retry", failed)
	p.next(t, "Engineer", "retry")
}

func TestDeliveryPartialAmend(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	rejected := p.repair(t)
	r := p.next(t, "Reviewer", "candidate")
	r.finish(t, "changes_requested", "Handle two arguments and check on phone")
	e := p.next(t, "Engineer", "correction")
	e.run(t, fields{"argv": []string{"sh", "-ec", `sed -i '2i if [ "$#" -eq 2 ]; then echo "[$1,$2]"; exit; fi' list
 git -c user.name=Example -c user.email=writer@example.test commit -qam corrected --amend`}}, true)
	amended := e.run(t, fields{"argv": []string{"git", "rev-parse", "HEAD"}}, true)
	e.act(t, "needphone", "wait", fields{"event": "device", "detail": "Still need device"})
	e.finish(t, "blocked", "Amended the fix. Awaiting verification on phone before submitting.")
	s := p.returned(t, e.Session)
	i := s.Invocations[3]
	wantExit(t, daemon.stop(t), 0)
	daemon = p.startOrreryd(t, true)
	p.control(t, "online", "signal", fields{"event": "device", "detail": "phone ready"})
	next := p.next(t, "Engineer", "device")
	head := next.run(t, fields{"argv": []string{"git", "rev-parse", "HEAD"}}, true)
	if i.Revision != amended || head != amended {
		t.Errorf("amended %s, rejected %s, resumed %s", amended, rejected, head)
	}
}
func TestDeliveryRestoreReplaced(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	p.accept(t)
	d := p.ship(t)
	d.finish(t, "done", "Pending device verification")
	p.returned(t, d.Session)
	if err := os.WriteFile(p.target, []byte("#!"+p.shell+"\necho replacement\n"), 0700); err != nil {
		t.Fatal(err)
	}
	p.control(t, "restore", "grant", fields{"candidate": "fixed", "destinations": []string{p.target}})
	if s := p.inspect(t, 0).Design; s.Releases[0].Released {
		t.Fatal("fresh grant trusted obsolete receipt")
	}
	sh := p.next(t, "Shipper", "accepted")
	result := sh.act(t, "restore-file", "publish", p.target)
	if !result.GetEffect().GetChanged() {
		t.Fatal(result)
	}
	sh.finish(t, "released", "Restored")
	if s := p.returned(t, sh.Session); !s.Releases[0].Released || len(s.Releases[0].Attempts) != 2 {
		t.Fatal(s.Releases)
	}
}

func TestDeliveryAwaitAssembly(t *testing.T) {
	p, d := routingSetup(t)
	d.act(t, "one", "commission", orderedChange("wire", "wire"))
	wire := p.next(t, "Engineer", "commission")
	a := orderedChange("render", "list")
	a["integrates"] = []string{"wire"}
	d.act(t, "two", "commission", a)
	render := p.next(t, "Engineer", "commission")
	d.send(t, fields{"prose": "Combine"})
	p.returned(t, d.Session)
	rev := wire.commit(t, "echo wire >wire")
	wire.finish(t, "ready", "For assembly")
	p.returned(t, wire.Session)
	routingMerge(t, render, rev)
	render.commit(t, "sed -i 's/:-null/-/' list")
	render.act(t, "sub", "submit", fields{"id": "fixed", "changes": []string{"wire", "render"}})
	render.act(
		t,
		"w",
		"wait",
		fields{
			"event":             "reviewed",
			"change":            "render",
			"requireAcceptance": true,
			"detail":            "verify final acceptance before handing back",
		},
	)
	render.finish(t, "ready", "Ready for Review")
	p.accept(t)
	s := p.until(t, func(s *v1.Design) bool { return s.Waits[0].Satisfied })
	if len(s.Invocations) != 5 {
		t.Fatal("premature Director", s.Invocations)
	}
	render = p.next(t, "Engineer", "reviewed")
	render.finish(t, "ready", "Acceptance confirmed")
	d = p.next(t, "Director", "accepted")
	d.act(t, "finish", "fulfill", fields{"explanation": "Combined repair accepted"})
}

func TestDeliveryReleaseOverlap(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "dev", "wait", fields{"event": "device-ready", "detail": "Check the populated case on the device"})
	e.act(t, "sub", "submit", fields{"id": "fixed"})
	e.finish(t, "ready", "Candidate offered, still owe the device exercise")
	r := p.next(t, "Reviewer", "candidate")
	p.control(t, "online", "signal", fields{"event": "device-ready", "detail": "Available"})
	follow := p.next(t, "Engineer", "device-ready")
	r.finish(t, "accepted", "Verified")
	ship := p.next(t, "Shipper", "accepted")
	ship.act(t, "install", "publish", p.target)
	ship.finish(t, "released", "Installed")
	s := p.returned(t, ship.Session)
	if !s.Releases[0].Released || len(s.Invocations) != 5 {
		t.Fatal("expected publication without a premature fulfillment turn", s.Invocations)
	}
	follow.act(
		t,
		"verified",
		"observe",
		fields{"text": "Device output matches [3]", "blueprints": []string{"populated"}},
	)
	follow.finish(t, "ready", "Device verified")
	if s = p.returned(t, follow.Session); len(s.Invocations) != 6 {
		t.Fatal("missing Director handoff", s.Invocations)
	}
	d := p.next(t, "Director", "released")
	p.fulfill(t, d)
}

func TestDeliveryAssemblyResume(t *testing.T) {
	p, d := routingSetup(t)
	d.act(t, "one", "commission", orderedChange("wire", "wire"))
	wire := p.next(t, "Engineer", "commission")
	a := orderedChange("render", "list")
	a["integrates"] = []string{"wire"}
	d.act(t, "two", "commission", a)
	e := p.next(t, "Engineer", "commission")
	d.send(t, fields{"prose": "Combine"})
	p.returned(t, d.Session)
	rev := wire.commit(t, "echo wire >wire")
	wire.finish(t, "ready", "For assembly")
	p.returned(t, wire.Session)
	routingMerge(t, e, rev)
	combined := e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "need", "wait", fields{"event": "phone", "detail": "Exercise assembly before submission"})
	e.finish(t, "blocked", "Assembly committed. Device needed before submission")
	s := p.returned(t, e.Session)
	p.control(t, "online", "signal", fields{"event": "phone", "detail": "Available"})
	follow := p.next(t, "Engineer", "phone")
	head := follow.run(t, fields{"argv": []string{"git", "rev-parse", "HEAD"}}, true)
	if head != combined || s.Invocations[2].OutsideScope {
		t.Fatal("lost partial assembly", head, s.Invocations[2])
	}
	follow.act(t, "offer", "submit", fields{"id": "combined", "changes": []string{"wire", "render"}})
	follow.finish(t, "ready", "Combined on the verified device")
	p.next(t, "Reviewer", "candidate")
}

func TestDeliveryAddedCheck(t *testing.T) {
	p, d := routingSetup(t)
	d.act(t, "work", "commission", orderedChange("render", "list"))
	d.send(t, fields{"prose": "Review"})
	p.returned(t, d.Session)
	e := p.next(t, "Engineer", "commission")
	head := e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "offer", "submit", fields{"id": "fixed"})
	e.finish(t, "ready", "Fixed")
	p.accept(t)
	d = p.next(t, "Director", "accepted")
	d.send(t, fields{"prose": "Owner adding one check"})
	p.returned(t, d.Session)
	a := p.agreement()
	a["operationId"], a["expectedGeneration"] = "plus", 1
	a["checks"] = []string{"./check", "test -x ./list"}
	if code, b := p.request(t, "Agree", a); code != 200 {
		t.Fatal(b)
	}
	d = p.next(t, "Director", "amendment")
	d.generation = 2
	d.act(
		t,
		"keep",
		"retain",
		fields{
			"subject":     fields{"kind": "SUBJECT_KIND_CANDIDATE", "id": "fixed"},
			"explanation": "Same software and review scope. Run the additional check.",
		},
	)
	state := p.until(t, func(s *v1.Design) bool { return len(s.Candidates[0].Checks) == 2 })
	extra := observed(t, state, state.Candidates[0].Checks[1])
	if extra.Generation != 2 || extra.Revision != head || extra.GetExitCode() != 0 ||
		extra.Argv[2] != "test -x ./list" ||
		len(state.Reviews) != 1 ||
		checkStarts(state) != 2 ||
		len(state.Invocations) != 5 {
		t.Fatal(extra, state.Invocations)
	}
	d.act(t, "finish", "fulfill", fields{"explanation": "Accepted behavior and additional check verified"})
}

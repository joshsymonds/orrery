package integration_test

import (
	"os"
	"slices"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/waittest"
)

func TestDeliveryAmendCorrection(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startVadad(t, true)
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
	s := p.inspect(t, 0).Design
	if len(s.Reviews) != 2 || s.Candidates[1].Revision != s.Invocations[2].Revision {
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
	if len(s.Invocations) != 3 || !directorNotified(s) {
		t.Fatal("expected one actionable Director return", s.Invocations)
	}
	d = p.next(t, "Director", "accepted")
	d.act(t, "finish", "fulfill", fields{"explanation": "Acceptance fulfills the Design"})
}

func TestDeliveryPausedAmendment(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startVadad(t, true)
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
		!directorNotified(s) || s.Notices[len(s.Notices)-1].DeliveredTo != "" {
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
	daemon := p.startVadad(t, true)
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
	if len(s.Invocations) != 1 || len(s.Notices) != 2 || s.Notices[1].Recipient != "owner" ||
		s.Notices[1].Source != failed {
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
	daemon := p.startVadad(t, true)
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
	i := s.Invocations[2]
	wantExit(t, daemon.stop(t), 0)
	daemon = p.startVadad(t, true)
	p.control(t, "online", "signal", fields{"event": "device", "detail": "phone ready"})
	next := p.next(t, "Engineer", "device")
	head := next.run(t, fields{"argv": []string{"git", "rev-parse", "HEAD"}}, true)
	if i.Revision != amended || head != amended {
		t.Errorf("amended %s, rejected %s, resumed %s", amended, rejected, head)
	}
}
func TestDeliveryRestoreReplaced(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startVadad(t, true)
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
	p := newDeliveryProject(t)
	held := p.holdFirstCheck(t)
	daemon := p.startVadad(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.agree(t)
	d := p.next(t, "Director", "agreement")
	d.act(t, "one", "commission", orderedChange("wire", "wire"))
	wire := p.next(t, "Engineer", "commission")
	a := orderedChange("render", "list")
	a["integrates"] = []string{"wire"}
	d.act(t, "two", "commission", a)
	render := p.next(t, "Engineer", "commission")
	d.send(t, fields{"prose": "Combine"})
	p.returned(t, d.Session)
	// The baseline is deliberately broken. Its isolated check must neither
	// delay integration in the Engineer's tree nor block the fixed Candidate.
	render.act(t, "baseline", "capture", fields{"revision": p.base, "async": true, "argv": []string{"./check"}})
	guard, stop := waittest.Guard(t)
	defer stop()
	select {
	case conn := <-held:
		defer conn.Close()
		rev := wire.commit(t, "echo wire >wire")
		wire.finish(t, "ready", "For assembly")
		p.returned(t, wire.Session)
		render.notice(t, wire.Session, rev)
		routingMerge(t, render, rev)
		render.commit(t, "sed -i 's/:-null/-/' list")
		conn.Close()
	case <-guard:
		t.Fatal("baseline check never started")
	}
	after := p.until(t, func(s *v1.Design) bool {
		return slices.ContainsFunc(s.Observations, func(o *v1.Observation) bool { return o.Id == "baseline" })
	})
	if o := observed(t, after, "baseline"); o.Revision != p.base || o.GetExitCode() != 1 {
		t.Fatal("baseline result attached to the wrong inputs", o)
	}
	render.act(t, "sub", "submit", fields{"id": "fixed", "changes": []string{"wire", "render"}})
	for _, read := range []struct {
		part, id, want string
	}{
		{"pressure", "baseline", "baseline"},
		{"verification", "fixed", p.base},
	} {
		input := fields{"designId": "list", "part": read.part, "id": read.id}
		report := render.run(t, fields{"tool": "delivery_inspect", "input": input}, true)
		if !strings.Contains(report, read.want) {
			t.Errorf("%s lost the comparison: %s", read.part, report)
		}
	}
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
	if len(s.Invocations) != 4 {
		t.Fatal("premature Director", s.Invocations)
	}
	render = p.next(t, "Engineer", "reviewed")
	render.finish(t, "ready", "Acceptance confirmed")
	d = p.next(t, "Director", "accepted")
	d.act(t, "finish", "fulfill", fields{"explanation": "Combined repair accepted"})
}

func TestDeliveryReleaseOverlap(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startVadad(t, true)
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
	if !s.Releases[0].Released || len(s.Invocations) != 4 {
		t.Fatal("expected publication without a premature fulfillment turn", s.Invocations)
	}
	follow.act(
		t,
		"verified",
		"observe",
		fields{"text": "Device output matches [3]", "blueprints": []string{"populated"}},
	)
	follow.finish(t, "ready", "Device verified")
	if s = p.returned(t, follow.Session); len(s.Invocations) != 4 || !directorNotified(s) {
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
	e.notice(t, wire.Session, rev)
	routingMerge(t, e, rev)
	combined := e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "need", "wait", fields{"event": "phone", "detail": "Exercise assembly before submission"})
	e.finish(t, "blocked", "Assembly committed. Device needed before submission")
	s := p.returned(t, e.Session)
	p.control(t, "online", "signal", fields{"event": "phone", "detail": "Available"})
	follow := p.next(t, "Engineer", "phone")
	head := follow.run(t, fields{"argv": []string{"git", "rev-parse", "HEAD"}}, true)
	if head != combined || s.Invocations[1].OutsideScope {
		t.Fatal("lost partial assembly", head, s.Invocations[1])
	}
	follow.act(t, "offer", "submit", fields{"id": "combined", "changes": []string{"wire", "render"}})
	follow.finish(t, "ready", "Combined on the verified device")
	p.next(t, "Reviewer", "candidate")
}

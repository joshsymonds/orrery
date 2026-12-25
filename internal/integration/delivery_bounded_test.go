package integration_test

import (
	"encoding/json/v2"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func boundedProject(t *testing.T) *deliveryProject {
	t.Helper()
	p := newDeliveryProject(t)
	p.bounded = true
	return p
}

func wave(t *testing.T, p *deliveryProject, rev string) []*deliveryPeer {
	t.Helper()
	peers := make([]*deliveryPeer, 4)
	scopes := map[string]string{
		"conformance": "unrequested limits", "specified protective controls": "test evidence",
		"performance": "representative load", "test parsimony": "tautologies",
	}
	for j := range peers {
		r := p.next(t, "Reviewer", "discovery")
		for _, want := range []string{rev, "list prints []", "./check", "semantic boundary", "zero Findings"} {
			if !strings.Contains(r.Prompt, want) {
				t.Fatalf("missing %q: %s", want, r.Prompt)
			}
		}
		if strings.Contains(r.Prompt, "Hard deadline") || strings.Contains(r.Prompt, "Soft targets") {
			t.Fatal("legacy quota in prompt")
		}
		for scope, detail := range scopes {
			if strings.Contains(r.Prompt, "Independent read-only "+scope) && strings.Contains(r.Prompt, detail) {
				delete(scopes, scope)
				break
			}
		}
		peers[j] = r
	}
	if len(scopes) != 0 {
		t.Fatal("missing independent Review instructions", scopes)
	}
	return peers
}

func reviewWork(t *testing.T, p *deliveryProject, s *v1.Design, want map[string]int) {
	t.Helper()
	got := map[string]int{}
	for _, i := range s.Invocations {
		if i.Role == "Reviewer" {
			if i.ReviewTask == nil || i.ReviewTask.Sealed == 0 || i.State != "ended" ||
				i.ReviewTask.Deadline != 0 || i.ReviewTask.Started == 0 {
				t.Fatal("missing Review ledger or inherited deadline", i)
			}
			got[i.ReviewTask.Stage]++
		}
		if i.Cause == "correction" {
			got[i.Cause]++
		}
	}
	if !maps.Equal(got, want) || len(p.requests) != 0 {
		t.Fatalf("work %v, want %v, extra peers %d", got, want, len(p.requests))
	}
	if s.Delivered == nil {
		if _, err := os.Stat(p.target); !os.IsNotExist(err) {
			t.Fatalf("unexpected publication %v", err)
		}
		return
	}
	for _, file := range []string{"launches", "turns"} {
		data, err := os.ReadFile(filepath.Join(p.root, file))
		if err != nil || len(strings.Fields(string(data))) != len(s.Invocations) {
			t.Fatalf("extra work %s %s %v", file, data, err)
		}
	}
	if len(s.Releases) != 1 || len(s.Releases[0].Attempts) != 1 || len(s.Delivered.Observations) != 2 {
		t.Fatal(s.Releases)
	}
}

func TestBoundedClean(t *testing.T) {
	p := boundedProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	peers := wave(t, p, p.repair(t))
	peers[0].example(t, "probe", []string{"sh", "-ec", "echo x >repro.txt; ./list"}, 0, "[]")
	peers[1].example(t, "isolated", []string{"sh", "-ec", "test ! -e repro.txt"}, 0, "")
	for _, r := range peers {
		if !strings.Contains(r.Prompt, "test ") || !strings.Contains(r.Prompt, "example") {
			t.Fatal("missing complete test", r.Prompt)
		}
		r.finish(t, "done", "Exercised empty and populated lists. No gaps.")
	}
	r := p.next(t, "Reviewer", "decision")
	r.finish(t, "accepted", "All four independent challenges passed")
	s := p.fulfill(t, p.ship(t))
	reviewWork(t, p, s, map[string]int{"discovery": 4, "decision": 1})
	before := p.inspect(t, 0)
	wantExit(t, daemon.stop(t), 0)
	daemon = p.startOrreryd(t, true)
	p.agree(t)
	if after := p.inspect(t, 0); after.Version != before.Version {
		t.Fatal("work after Delivered", after)
	}
	reviewWork(t, p, s, map[string]int{"discovery": 4, "decision": 1})
	if len(s.Reviews) != 1 || s.Reviews[0].Execution != r.Session || len(s.Findings) != 0 ||
		len(s.Candidates[0].Checks) != 1 {
		t.Fatal(s)
	}
}

func TestBoundedDefect(t *testing.T)          { boundedDefect(t, false, false) }
func TestBoundedDelayedFix(t *testing.T)      { boundedDefect(t, true, false) }
func TestBoundedClosureRecovery(t *testing.T) { boundedDefect(t, false, true) }

func boundedDefect(t *testing.T, delay, interrupted bool) {
	t.Helper()
	p := boundedProject(t)
	driver := newClockDriver(t)
	p.env = clockEnv(p.env, driver)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	rev := e.commit(t, `sed -i 's/1:-null/2:-null/' list`)
	e.act(t, "submit", "submit", fields{"id": "bad"})
	e.finish(t, "ready", "List")
	peers := wave(t, p, rev)
	claim := fields{"failure": "Empty list produces [null]", "anchor": "list:2", "reproduce": "./list"}
	peers[0].act(t, "first", "claim", claim)
	peers[0].run(
		t,
		fields{
			"tool":  "delivery_act",
			"input": fields{"designId": "list", "generation": 1, "operationId": "lobby", "consult": "more"},
		},
		false,
	)
	peers[1].act(t, "copy", "claim", claim)
	peers[2].act(
		t,
		"pop",
		"claim",
		fields{"failure": "Populated list drops input", "anchor": "list:2", "reproduce": "./list 3"},
	)
	for _, r := range peers {
		r.finish(t, "done", "private-finder-text")
	}
	m := p.next(t, "Reviewer", "materiality")
	if !strings.Contains(m.Prompt, "[null]") || !strings.Contains(m.Prompt, "recurring cost") {
		t.Fatal(m.Prompt)
	}
	s := p.inspect(t, 0).Design
	if len(s.Findings) != 3 || s.Findings[1].DuplicateOf != "first" || s.Findings[2].DuplicateOf != "" {
		t.Fatal(s.Findings)
	}
	id := s.Findings[0].Id
	m.act(t, "weigh", "verdict", fields{"finding": id, "result": "blocking", "evidence": "private-impact"})
	m.act(t, "weigh-pop", "verdict", fields{"finding": "pop", "result": "blocking", "evidence": "private-reach"})
	m.finish(t, "done", "private-assessment")
	v := p.next(t, "Reviewer", "verification")
	second := p.next(t, "Reviewer", "verification")
	if strings.Contains(second.Prompt, "[null]") {
		v, second = second, v
	}
	if strings.Contains(second.Prompt, "private-") || strings.Contains(second.Prompt, "[null]") ||
		strings.Contains(v.Prompt, "drops input") {
		t.Fatal("verification leaked peer scope")
	}
	second.example(t, "repro-pop", []string{"./list", "3"}, 0, "[null]")
	second.act(
		t,
		"confirm-pop",
		"verdict",
		fields{"finding": "pop", "result": "confirmed", "evidence": "Reproduced in repro-pop"},
	)
	second.finish(t, "done", "Drops populated argument")
	if !strings.Contains(v.Prompt, "[null]") || strings.Contains(v.Prompt, "private-") {
		t.Fatal(v.Prompt)
	}
	v.run(t, fields{"tool": "delivery_inspect", "input": fields{"designId": "list", "part": "history"}}, false)
	v.example(t, "repro", []string{"./list"}, 0, "[null]")
	v.act(
		t,
		"confirm",
		"verdict",
		fields{"finding": id, "result": "confirmed", "evidence": "Reproduced [null] in repro"},
	)
	v.finish(t, "done", "Fails empty example")
	d := p.next(t, "Reviewer", "decision")
	if !strings.Contains(d.Prompt, "Reproduced") {
		t.Fatal(d.Prompt)
	}
	d.finish(t, "changes_requested", "Correct empty case")
	e = p.next(t, "Engineer", "correction")
	s = p.inspect(t, 0).Design
	var notices int
	for _, n := range s.Notices {
		if n.Cause == "correction" {
			notices++
		}
	}
	if notices != 1 || len(s.Reviews[0].Blockers) != 2 || len(s.Releases) != 0 ||
		!strings.Contains(e.Prompt, "first") ||
		!strings.Contains(e.Prompt, "pop") {
		t.Fatalf("want one batch of two confirmed failures, got %d notices, %v", notices, s.Reviews)
	}
	if delay {
		if err := driver.Advance(61 * time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	fixed := e.commit(t, `sed -i 's/2:-null/1-/' list`)
	e.act(t, "fix", "submit", fields{"id": "fixed"})
	e.finish(t, "ready", "Corrected")
	r := p.next(t, "Reviewer", "closure")
	wantWork := map[string]int{
		"discovery":    4,
		"materiality":  1,
		"verification": 2,
		"decision":     1,
		"correction":   1,
		"closure":      1,
	}
	if interrupted {
		r.finish(t, "inconclusive", "lost test evidence")
		d = p.next(t, "Director", "Review incomplete")
		d.act(
			t,
			"risk",
			"discovery",
			fields{"candidate": "fixed", "risk": "Corrected empty and nonempty cases lacked retest evidence"},
		)
		d.finish(t, "done", "authorized")
		p.returned(t, d.Session)
		for _, peer := range wave(t, p, fixed) {
			peer.finish(t, "done", "no additional failures")
		}
		r = p.next(t, "Reviewer", "closure")
		wantWork["discovery"] += 4
		wantWork["closure"]++
	}
	for _, want := range []string{rev, fixed, id, "affected interactions", "Empty list produces"} {
		if !strings.Contains(r.Prompt, want) {
			t.Fatal(r.Prompt)
		}
	}
	r.act(t, "resolved", "verdict", fields{"finding": id, "result": "fixed", "evidence": "./list prints []"})
	r.example(t, "closure-empty", []string{"./list"}, 0, "[]")
	r.example(t, "closure-pop", []string{"./list", "3"}, 0, "[3]")
	r.act(t, "resolved-pop", "verdict", fields{"finding": "pop", "result": "fixed", "evidence": "./list 3 prints [3]"})
	r.finish(t, "accepted", "Checked fix and populated case")
	s = p.fulfill(t, p.ship(t))
	reviewWork(t, p, s, wantWork)
	if len(s.Reviews) != wantWork["closure"]+1 || len(s.Candidates[0].Checks) != 1 || len(s.Candidates[1].Checks) != 1 {
		t.Fatal(s)
	}
}

func TestBoundedNoDeadline(t *testing.T) {
	p := boundedProject(t)
	driver := newClockDriver(t)
	p.env = clockEnv(p.env, driver)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	peers := wave(t, p, p.repair(t))
	peers[0].finish(t, "done", "checked")
	p.returned(t, peers[0].Session)
	if err := driver.Advance(2 * time.Hour); err != nil {
		t.Fatal(err)
	}
	peers[1].example(t, "late-probe", []string{"./list"}, 0, "[]")
	for _, peer := range peers[1:] {
		peer.finish(t, "done", "verified")
	}
	p.next(t, "Reviewer", "decision").finish(t, "accepted", "independent verification")
	reviewWork(t, p, p.fulfill(t, p.ship(t)), map[string]int{"discovery": 4, "decision": 1})
}

func TestBoundedRecovery(t *testing.T) {
	p := boundedProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	rev := p.repair(t)
	peers := wave(t, p, rev)
	peers[0].finish(t, "done", "empty example holds")
	before := p.returned(t, peers[0].Session).Reviews[0]
	wantExit(t, daemon.stop(t), 0)
	daemon = p.startOrreryd(t, true)
	peers[1].finish(t, "blocked", "missing required evidence")
	for _, r := range peers[2:] {
		r.finish(t, "done", "checks hold")
	}
	d := p.next(t, "Director", "Review incomplete")
	after := p.inspect(t, 0).Design.Reviews[0]
	if before.Deadline != after.Deadline || before.Remaining != after.Remaining || after.Gap == "" {
		t.Fatal(after)
	}
	d.run(
		t,
		fields{
			"tool":  "delivery_act",
			"input": fields{"designId": "list", "operationId": "ordinary", "generation": 1, "retryReview": "fixed"},
		},
		false,
	)
	d.act(
		t,
		"approve",
		"discovery",
		fields{"candidate": "fixed", "risk": "required evidence absent for concurrent output"},
	)
	d.finish(t, "done", "authorized")
	p.returned(t, d.Session)
	for _, r := range wave(t, p, rev) {
		r.finish(t, "blocked", "still missing")
	}
	p.next(t, "Director", "Review incomplete")
	code, _ := p.request(
		t,
		"Control",
		fields{
			"designId":    "list",
			"generation":  1,
			"operationId": "third",
			"discovery":   fields{"candidate": "fixed", "risk": "missing evidence"},
		},
	)
	if code == 200 {
		t.Fatal("third pass")
	}
	s := p.inspect(t, 0).Design
	reviewWork(t, p, s, map[string]int{"discovery": 8})
	if len(s.Reviews) != 2 || s.Reviews[1].Remaining != 0 ||
		s.Reviews[1].Deadline != 0 ||
		len(s.Releases) > 0 {
		t.Fatal(s)
	}
}

func TestBoundedSupersession(t *testing.T) {
	p := boundedProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	peers := wave(t, p, p.repair(t))
	p.control(t, "replace", "replaceEngineer", "render")
	e := p.next(t, "Engineer", "replacement")
	e.run(
		t,
		fields{
			"tool": "delivery_act",
			"input": fields{
				"designId":    "list",
				"generation":  1,
				"operationId": "swap",
				"submit":      fields{"id": "another"},
			},
		},
		false,
	)
	amendment := p.agreement()
	amendment["operationId"] = "new-goal"
	amendment["expectedGeneration"] = 1
	amendment["intent"] = "New constraints"
	if code, body := p.request(t, "Agree", amendment); code != 200 {
		t.Fatal(body)
	}
	p.next(t, "Director", "amendment")
	for _, r := range peers {
		s := p.returned(t, r.Session)
		if len(s.Releases) != 0 || s.Reviews[0].Gap != "superseded" {
			t.Fatal(s)
		}
	}
	reviewWork(t, p, p.inspect(t, 0).Design, map[string]int{"discovery": 4})
}

func TestBoundedCheckRecovery(t *testing.T) {
	for _, status := range []string{"accepted", "awaiting_checks"} {
		t.Run(status, func(t *testing.T) {
			p := boundedProject(t)
			stepReadoptWrite(t, filepath.Join(p.repo, "check"), "#!"+p.shell+"\ntest -f deps/ready\n")
			stepReadoptWrite(t, filepath.Join(p.repo, ".gitignore"), "deps/\n")
			p.git(t, "add", ".")
			p.git(t, "commit", "-qm", "dependency")
			p.base = p.git(t, "rev-parse", "HEAD")
			daemon := p.startOrreryd(t, true)
			defer func() { wantExit(t, daemon.stop(t), 0) }()
			for _, r := range wave(t, p, p.repair(t)) {
				r.finish(t, "done", "Exercised CLI")
			}
			d := p.next(t, "Reviewer", "decision")
			d.finish(t, status, "Local examples passed")
			s := p.until(t, func(s *v1.Design) bool {
				return len(s.Candidates[0].Checks) > 0 &&
					(s.Reviews[0].Sealed != 0 || s.Reviews[0].Stage == "awaiting_checks")
			})
			if len(s.Releases) != 0 {
				t.Fatal("released on failed check")
			}
			failed := s.Candidates[0].Checks[0]
			p.git(t, "config", "--local", "orrery.checkSetup", "mkdir deps && touch deps/ready")
			p.control(t, "provision", "environment", fields{"activate": "host"})
			repair := p.next(t, "Engineer", "mandatory check failed")
			repair.act(t, "restore", "retryCheck", failed)
			p.until(t, func(d *v1.Design) bool { return d.Candidates[0].Checks[0] != failed })
			repair.finish(t, "ready", "Dependency restored, original Candidate unchanged")
			p.returned(t, repair.Session)
			if status == "awaiting_checks" {
				p.next(t, "Reviewer", "decision").finish(t, "accepted", "Reviewed recovered receipt")
			}
			p.next(t, "Shipper", "accepted")
			s = p.inspect(t, 0).Design
			if len(s.Reviews) != 1 || checkStarts(s) != 2 || observed(t, s, failed).GetExitCode() == 0 {
				t.Fatal(s)
			}
		})
	}
}

func TestBoundedLegacyLimits(t *testing.T) {
	p := boundedProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	a := p.agreement()
	a["reviewLimits"] = fields{"capacity": 1, "starts": 6}
	if code, body := p.request(t, "Agree", a); code != 200 {
		t.Fatal(body)
	}
	d := p.next(t, "Director", "agreement")
	d.act(t, "commission", "commission", orderedChange("render", "list"))
	d.finish(t, "done", "commissioned")
	e := p.next(t, "Engineer", "commission")
	rev := e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "submit", "submit", fields{"id": "fixed"})
	e.finish(t, "ready", "Ready")
	for _, peer := range wave(t, p, rev) {
		peer.finish(t, "done", "verified")
	}
	p.next(t, "Reviewer", "decision").finish(t, "accepted", "reviewed")
	p.next(t, "Director", "accepted")
	reviewWork(t, p, p.inspect(t, 0).Design, map[string]int{"discovery": 4, "decision": 1})
}

func TestBoundedAssembly(t *testing.T)      { boundedAssembly(t, false) }
func TestBoundedMixedAssembly(t *testing.T) { boundedAssembly(t, true) }
func boundedAssembly(t *testing.T, mixed bool) {
	t.Helper()
	p := boundedProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.agree(t)
	d := p.next(t, "Director", "agreement")
	wire := orderedChange("wire", "wire")
	wire["target"] = "Released"
	d.act(t, "input", "commission", wire)
	render := orderedChange("render", "list")
	render["integrates"] = []string{"wire"}
	render["target"] = "Released"
	render["objective"] = "Assemble list"
	d.act(t, "assemble", "commission", render)
	d.finish(t, "done", "commissioned")
	a, b := p.pair(t, "Engineer", "commission", "Assemble list")
	rev := b.commit(t, "echo bad >wire")
	b.finish(t, "ready", "input")
	p.returned(t, b.Session)
	a.run(t, fields{"argv": []string{"git", "merge", "--ff-only", rev}}, true)
	head := a.commit(t, "sed -i 's/:-null/-/' list")
	submit := func(e *deliveryPeer, id string) {
		t.Helper()
		e.act(t, id, "submit", fields{"id": id, "changes": []string{"wire", "render"}})
		e.finish(t, "ready", "combined")
	}
	submit(a, "combined")
	peers := wave(t, p, head)
	peers[0].act(
		t,
		"wire-format",
		"claim",
		fields{"failure": "wire incompatible with list", "anchor": "wire", "reproduce": "cat wire"},
	)
	if mixed {
		peers[1].act(
			t,
			"list-format",
			"claim",
			fields{"failure": "list output misses wire", "anchor": "list", "reproduce": "./list"},
		)
	}
	for _, r := range peers {
		r.finish(t, "done", "checked")
	}
	ids := []string{"wire-format"}
	if mixed {
		ids = append(ids, "list-format")
	}
	m := p.next(t, "Reviewer", "materiality")
	for _, id := range ids {
		m.act(t, "block-"+id, "verdict", fields{"finding": id, "result": "blocking", "evidence": "incompatible"})
	}
	m.finish(t, "done", "incompatible")
	for range ids {
		v := p.next(t, "Reviewer", "verification")
		id := "wire-format"
		if strings.Contains(v.Prompt, "list-format") {
			id = "list-format"
		}
		v.act(t, "verify-"+id, "verdict", fields{"finding": id, "result": "confirmed", "evidence": "wire says bad"})
		v.finish(t, "done", "observed")
	}
	d = p.next(t, "Reviewer", "decision")
	d.act(t, "route", "correct", fields{"change": "wire", "finding": "wire-format"})
	d.finish(t, "changes_requested", "fix wire")
	if mixed {
		a, b = p.pair(t, "Engineer", "correction", "Assemble list")
		if strings.Contains(a.Prompt, "Subject: change wire") {
			a, b = b, a
		}
		early := fields{"id": "premature", "changes": []string{"wire", "render"}}
		input := fields{"designId": "list", "generation": 1, "operationId": "early", "submit": early}
		a.run(t, fields{"tool": "delivery_act", "input": input}, false)
	} else {
		b = p.next(t, "Engineer", "correction")
	}
	corrected := b.commit(t, "echo good >wire")
	b.finish(t, "ready", "corrected input")
	if mixed {
		p.returned(t, b.Session)
		a.notice(t, b.Session, "reassemble", corrected)
	} else {
		a = p.next(t, "Engineer", "reassemble")
	}
	a.run(t, fields{"argv": []string{"git", "merge", "--ff-only", corrected}}, true)
	if mixed {
		a.commit(t, "echo '# revised' >>list")
	}
	submit(a, "corrected")
	r := p.next(t, "Reviewer", "closure")
	r.act(
		t,
		"gap",
		"verdict",
		fields{"finding": "wire-format", "result": "remaining", "evidence": "still incompatible"},
	)
	r.finish(t, "accepted", "conflicting verdict")
	p.next(t, "Director", "Review incomplete")
	s := p.inspect(t, 0).Design
	if len(s.Reviews) != 2 || s.Reviews[1].Conclusion != v1.Conclusion_CONCLUSION_INCONCLUSIVE || len(s.Releases) != 0 {
		t.Fatal(s)
	}
}

func TestReviewInterfacePlanning(t *testing.T) {
	for _, extra := range []bool{false, true} {
		t.Run(
			map[bool]string{false: "covered", true: "uncovered"}[extra],
			func(t *testing.T) { reviewInterface(t, extra) },
		)
	}
}

func reviewInterface(t *testing.T, extra bool) {
	t.Helper()
	p := boundedProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	a := p.agreement()
	a["reviewLimits"] = fields{"capacity": 2, "starts": 11}
	if code, body := p.request(t, "Agree", a); code != 200 {
		t.Fatal(body)
	}
	d := p.next(t, "Director", "agreement")
	m := orderedChange("render", ".")
	d.act(t, "commission", "commission", m)
	d.finish(t, "done", "commissioned")
	e := p.next(t, "Engineer", "commission")
	e.commit(t, `sed -i 's/:-null/-/' list
python3 - <<'PY'
open("contract.go","w").write("package demo\nvar (\nSharedReader=func(){\n"+"// x\n"*21000+"}\nSharedWriter=func(){}\n)\n")
open("client.go","w").write("package demo\nfunc Caller(){SharedReader();SharedWriter()\n"+"// y\n"*21000+"}\n")
PY`)
	e.act(t, "submit", "submit", fields{"id": "fixed"})
	e.finish(t, "ready", "combined")
	planner := p.nextPacket(t, "Reviewer", "mapping", 512<<10)
	if !strings.Contains(planner.Prompt, "repeated setup") {
		t.Fatal("mapping missed shared test costs")
	}
	if !strings.Contains(planner.Prompt, "SharedReader") || !strings.Contains(planner.Prompt, "SharedWriter") {
		t.Fatal("missing resolved dependencies", planner.Prompt)
	}
	count := 8
	questions := []fields{}
	if extra {
		questions = append(
			questions,
			fields{
				"groups":   []int{0, 1},
				"focus":    []int{0, 0},
				"question": "Does rollback restore reader state?",
				"gap":      "The failure path spans both stores.",
			},
		)
		count++
	}
	result, err := json.Marshal(fields{"summary": "Checked both boundaries", "investigations": questions})
	if err != nil {
		t.Fatal(err)
	}
	planner.finish(t, "done", string(result))
	peers := make([]*deliveryPeer, 0, count)
	targeted := 0
	for range count {
		r := p.nextPacket(t, "Reviewer", "discovery", 512<<10)
		if !strings.Contains(r.Prompt, "SharedReader") || !strings.Contains(r.Prompt, "SharedWriter") {
			t.Fatal("missing context")
		}
		if strings.Contains(r.Prompt, "Does rollback restore reader state?") {
			targeted++
			if !strings.Contains(r.Prompt, "// x") || !strings.Contains(r.Prompt, "// y") {
				t.Fatal("missing primary code for investigation")
			}
		}
		peers = append(peers, r)
	}
	s := p.inspect(t, 0).Design
	if len(s.Reviews[0].Assignments) != count+1 || targeted != count-8 {
		t.Fatal("wrong assignments", s.Reviews[0].Assignments, targeted)
	}
	for _, r := range peers {
		r.finish(t, "done", "checked both interfaces")
	}
	p.next(t, "Reviewer", "decision").finish(t, "accepted", "interactions covered")
	p.next(t, "Director", "accepted")
	reviewWork(t, p, p.inspect(t, 0).Design, map[string]int{"mapping": 1, "discovery": count, "decision": 1})
}

func TestBoundedCheckDefect(t *testing.T) {
	p := boundedProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	bad := e.commit(t, "echo '# still broken' >> list")
	e.act(t, "submit", "submit", fields{"id": "broken"})
	e.finish(t, "ready", "submitted")
	for _, r := range wave(t, p, bad) {
		r.finish(t, "done", "no claims")
	}
	p.next(t, "Reviewer", "decision").finish(t, "accepted", "no blockers found")
	s := p.until(t, func(s *v1.Design) bool { return len(s.Candidates[0].Checks) > 0 && s.Reviews[0].Sealed != 0 })
	if len(s.Releases) != 0 ||
		!slices.ContainsFunc(
			s.Invocations,
			func(i *v1.Invocation) bool { return i.Cause == "mandatory check failed" && i.Role == "Engineer" },
		) {
		t.Fatal("missing check repair or unexpected release", s.Notices)
	}
	e = p.next(t, "Engineer", "mandatory check failed")
	fixed := e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "fixed", "submit", fields{"id": "fixed"})
	e.finish(t, "ready", "fixed failed check")
	r := p.next(t, "Reviewer", "closure")
	if !strings.Contains(r.Prompt, bad) || !strings.Contains(r.Prompt, fixed) {
		t.Fatal("no delta")
	}
	r.finish(t, "accepted", "verified check fix and preserved behavior")
	s = p.fulfill(t, p.ship(t))
	reviewWork(t, p, s, map[string]int{"discovery": 4, "decision": 1, "closure": 1})
	if checkStarts(s) != 1 || len(s.Candidates[0].Checks) != 1 || len(s.Candidates[1].Checks) != 1 ||
		observed(
			t,
			s,
			s.Candidates[0].Checks[0],
		).GetExitCode() ==
			0 || observed(t, s, s.Candidates[1].Checks[0]).GetExitCode() != 0 {
		t.Fatal("missing check on corrected revision")
	}
}

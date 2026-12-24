package integration_test

import (
	"maps"
	"os"
	"path/filepath"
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
	peers := make([]*deliveryPeer, 3)
	var prompts string
	for j := range peers {
		r := p.next(t, "Reviewer", "discovery")
		for _, want := range []string{rev, "list prints []", "./check", "32000", "16000", "15 requests", "deadline", "zero Findings"} {
			if !strings.Contains(r.Prompt, want) {
				t.Fatalf("missing %q: %s", want, r.Prompt)
			}
		}
		prompts += r.Prompt
		peers[j] = r
	}
	for _, want := range []string{"conformance", "protective controls", "performance"} {
		if !strings.Contains(prompts, want) {
			t.Fatal("missing independent scope", want)
		}
	}
	return peers
}

func reviewWork(t *testing.T, p *deliveryProject, s *v1.Design, want map[string]int) {
	t.Helper()
	got := map[string]int{}
	for _, i := range s.Invocations {
		if i.Role == "Reviewer" {
			if i.ReviewTask == nil || i.ReviewTask.Sealed == 0 || i.State != "ended" ||
				i.ReviewTask.Deadline-i.ReviewTask.Started != (5*time.Minute).Milliseconds() {
				t.Fatal("missing Review ledger or deadline", i)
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
	peers[0].example(t, "probe", []string{"./list"}, 0, "[]")
	for _, r := range peers {
		if !strings.Contains(r.Prompt, "test ") || !strings.Contains(r.Prompt, "example") {
			t.Fatal("missing complete test", r.Prompt)
		}
		r.finish(t, "done", "Exercised empty and populated lists. No gaps.")
	}
	r := p.next(t, "Reviewer", "decision")
	r.finish(t, "accepted", "All three independent challenges passed")
	s := p.fulfill(t, p.ship(t))
	reviewWork(t, p, s, map[string]int{"discovery": 3, "decision": 1})
	before := p.inspect(t, 0)
	wantExit(t, daemon.stop(t), 0)
	daemon = p.startOrreryd(t, true)
	p.agree(t)
	if after := p.inspect(t, 0); after.Version != before.Version {
		t.Fatal("work after Delivered", after)
	}
	reviewWork(t, p, s, map[string]int{"discovery": 3, "decision": 1})
	if len(s.Reviews) != 1 || s.Reviews[0].Execution != r.Session || len(s.Findings) != 0 ||
		len(s.Candidates[0].Checks) != 1 {
		t.Fatal(s)
	}
}

func TestBoundedDefect(t *testing.T) {
	p := boundedProject(t)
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
	if !strings.Contains(m.Prompt, "[null]") {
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
	fixed := e.commit(t, `sed -i 's/2:-null/1-/' list`)
	e.act(t, "fix", "submit", fields{"id": "fixed"})
	e.finish(t, "ready", "Corrected")
	r := p.next(t, "Reviewer", "closure")
	for _, want := range []string{rev, fixed, id, "affected interactions"} {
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
	reviewWork(
		t,
		p,
		s,
		map[string]int{
			"discovery":    3,
			"materiality":  1,
			"verification": 2,
			"decision":     1,
			"correction":   1,
			"closure":      1,
		},
	)
	if len(s.Reviews) != 2 || len(s.Candidates[0].Checks) != 1 || len(s.Candidates[1].Checks) != 1 {
		t.Fatal(s)
	}
}

func TestBoundedDeadline(t *testing.T) {
	p := boundedProject(t)
	driver := newClockDriver(t)
	p.env = clockEnv(p.env, driver)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	peers := wave(t, p, p.repair(t))
	peers[0].finish(t, "done", "checked")
	p.returned(t, peers[0].Session)
	if err := driver.Advance(6 * time.Minute); err != nil {
		t.Fatal(err)
	}
	p.next(t, "Director", "Review incomplete")
	s := p.returned(t, peers[2].Session)
	reviewWork(t, p, s, map[string]int{"discovery": 3})
	if len(s.Releases) != 0 || len(s.Reviews) != 1 || s.Reviews[0].Conclusion != v1.Conclusion_CONCLUSION_INCONCLUSIVE {
		t.Fatal(s)
	}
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
	peers[2].finish(t, "done", "security controls hold")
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
	reviewWork(t, p, s, map[string]int{"discovery": 6})
	if len(s.Reviews) != 2 || s.Reviews[1].Remaining >= before.Remaining || s.Reviews[1].Deadline != before.Deadline ||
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
	reviewWork(t, p, p.inspect(t, 0).Design, map[string]int{"discovery": 3})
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
			p.control(t, "restore", "retry", failed)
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

func TestBoundedReserve(t *testing.T) {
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
	e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "submit", "submit", fields{"id": "fixed"})
	e.finish(t, "ready", "Ready")
	p.next(t, "Director", "Review incomplete")
	s := p.inspect(t, 0).Design
	if len(s.Reviews[0].Assignments) != 0 || s.Reviews[0].Gap == "" || len(s.Releases) != 0 {
		t.Fatal(s)
	}
}

func TestBoundedAssembly(t *testing.T) {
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
	for _, r := range peers {
		r.finish(t, "done", "checked")
	}
	verdict := func(stage, result string) {
		t.Helper()
		r := p.next(t, "Reviewer", stage)
		r.act(t, result, "verdict", fields{"finding": "wire-format", "result": result, "evidence": "wire says bad"})
		r.finish(t, "done", "observed")
	}
	verdict("materiality", "blocking")
	verdict("verification", "confirmed")
	d = p.next(t, "Reviewer", "decision")
	d.act(t, "route", "correct", fields{"change": "wire", "finding": "wire-format"})
	d.finish(t, "changes_requested", "fix wire")
	b = p.next(t, "Engineer", "correction")
	corrected := b.commit(t, "echo good >wire")
	b.finish(t, "ready", "corrected input")
	a = p.next(t, "Engineer", "reassemble")
	a.run(t, fields{"argv": []string{"git", "merge", "--ff-only", corrected}}, true)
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

func TestBoundedPairCapacity(t *testing.T) {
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
open("contract.lang","w").write("def SharedReader()\ndef SharedWriter()\n"+"# x\n"*26000)
open("client.lang","w").write("SharedReader()\nSharedWriter()\n"+"# y\n"*26000)
PY`)
	e.act(t, "submit", "submit", fields{"id": "fixed"})
	e.finish(t, "ready", "combined")
	var pairCount int
	for n := 0; n < 7; n += 2 {
		active := make([]*deliveryPeer, 0, min(2, 7-n))
		for range min(2, 7-n) {
			r := p.nextPacket(t, "Reviewer", "discovery", 512<<10)
			if !strings.Contains(r.Prompt, "SharedReader") || !strings.Contains(r.Prompt, "SharedWriter") {
				t.Fatal("missing context")
			}
			if strings.Contains(r.Prompt, "integration across") {
				pairCount++
			}
			active = append(active, r)
		}
		s := p.inspect(t, 0).Design
		var busy int
		for _, i := range s.Invocations {
			if i.Role == "Reviewer" && i.State == "running" {
				busy++
			}
		}
		if busy != len(active) || len(s.Reviews[0].Assignments) != 7 || s.Reviews[0].Remaining != 4 {
			t.Fatalf("busy %d, Review %v", busy, s.Reviews)
		}
		for _, r := range active {
			r.finish(t, "done", "checked both reference paths")
		}
	}
	if pairCount != 1 {
		t.Fatal("pair count", pairCount)
	}
	p.next(t, "Reviewer", "decision").finish(t, "accepted", "Interactions covered")
	p.next(t, "Director", "accepted")
	s := p.inspect(t, 0).Design
	reviewWork(t, p, s, map[string]int{"discovery": 7, "decision": 1})
}

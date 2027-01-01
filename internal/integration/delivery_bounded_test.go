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

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

func boundedProject(t *testing.T) *deliveryProject {
	t.Helper()
	p := newDeliveryProject(t)
	p.bounded = true
	return p
}

func reviewRating() fields {
	return fields{"impact": 3, "reach": 1, "frequency": 2, "persistence": 1}
}

func wave(t *testing.T, p *deliveryProject, rev string) []*deliveryPeer {
	t.Helper()
	peers := make([]*deliveryPeer, 5)
	scopes := map[string]string{
		"conformance":                   "missing behavior",
		"rigidity":                      "unrequested limits",
		"specified protective controls": "test evidence",
		"performance":                   "representative load",
		"test parsimony":                "tautologies",
	}
	for j := range peers {
		r := p.next(t, "Reviewer", "discovery")
		for _, want := range []string{rev, "list prints []", "Static analysis only", "semantic boundary", "zero Findings"} {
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
	for file, extra := range map[string]int{"launches": 1, "turns": p.turns[s.DirectorSession]} {
		data, err := os.ReadFile(filepath.Join(p.root, file))
		if err != nil ||
			len(
				slices.DeleteFunc(strings.Fields(string(data)), func(id string) bool { return id == "unattributed" }),
			) != len(
				s.Invocations,
			)+extra {
			t.Fatalf("extra work %s %s %v", file, data, err)
		}
	}
	if len(s.Releases) != 1 || len(s.Releases[0].Attempts) != 1 || len(s.Delivered.Observations) != 2 {
		t.Fatal(s.Releases)
	}
}

func TestBoundedClean(t *testing.T) {
	p := boundedProject(t)
	daemon := p.startVadad(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	peers := wave(t, p, p.repair(t))
	snapshot := peers[0].Cwd
	for _, peer := range peers[1:] {
		if peer.Cwd != snapshot || peer.Session == peers[0].Session {
			t.Fatal("expected independent readers of the same Candidate snapshot")
		}
	}
	peers[0].run(
		t,
		fields{
			"tool": "delivery_act",
			"input": fields{
				"operationId": "probe",
				"designId":    "list",
				"generation":  1,
				"capture":     fields{"argv": []string{"./check"}},
			},
		},
		false,
	)
	history := peers[0].run(
		t,
		fields{"tool": "delivery_inspect", "input": fields{"designId": "list", "part": "observations"}},
		true,
	)
	if strings.Contains(history, "green") || strings.Contains(history, "before") {
		t.Fatal("Discovery saw Engineer captures")
	}
	for _, read := range []struct{ part, id, want string }{
		{"source", "list", "echo"}, {"search", "echo", "echo"},
		{"files", "", "list"}, {"patch", "list", "echo"},
	} {
		result := peers[1].run(
			t,
			fields{
				"tool": "delivery_inspect",
				"input": fields{
					"designId": "list",
					"part":     read.part,
					"id":       read.id,
				},
			},
			true,
		)
		if !strings.Contains(result, read.want) {
			t.Fatalf("no frozen %s: %s", read.part, result)
		}
	}
	for _, r := range peers {
		if !strings.Contains(r.Prompt, "test ") || !strings.Contains(r.Prompt, "example") {
			t.Fatal("missing complete test", r.Prompt)
		}
		r.finish(t, "done", "Exercised empty and populated lists. No gaps.")
	}
	r := p.next(t, "Reviewer", "materiality")
	r.finish(t, "done", "All five independent challenges passed")
	s := p.fulfill(t, p.ship(t))
	if _, err := os.Stat(snapshot); !os.IsNotExist(err) {
		t.Fatalf("snapshot after Review: %v", err)
	}
	reviewWork(t, p, s, map[string]int{"discovery": 5, "materiality": 1})
	before := p.inspect(t, 0)
	wantExit(t, daemon.stop(t), 0)
	daemon = p.startVadad(t, true)
	p.agree(t)
	if after := p.inspect(t, 0); after.Version != before.Version {
		t.Fatal("work after Delivered", after)
	}
	reviewWork(t, p, s, map[string]int{"discovery": 5, "materiality": 1})
	if len(s.Reviews) != 1 || s.Reviews[0].Execution != r.Session || len(s.Findings) != 0 ||
		len(s.Candidates[0].Checks) != 0 {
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
	daemon := p.startVadad(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	rev := e.commit(t, `sed -i 's/1:-null/2:-null/' list`)
	e.example(t, "author-proof", []string{"./list"}, 0, "[null]")
	e.act(t, "submit", "submit", fields{"id": "bad"})
	e.finish(t, "ready", "List")
	peers := wave(t, p, rev)
	claim := fields{
		"rating":    reviewRating(),
		"failure":   "Empty list produces [null]",
		"anchor":    "list:2",
		"reproduce": "./list",
	}
	peers[0].run(
		t,
		fields{
			"tool": "delivery_act",
			"input": fields{
				"designId":    "list",
				"generation":  1,
				"operationId": "unrated",
				"claim":       fields{"failure": "empty", "anchor": "list", "reproduce": "list"},
			},
		},
		false,
	)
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
		fields{
			"rating":    reviewRating(),
			"failure":   "Populated list drops input",
			"anchor":    "list:2",
			"reproduce": "./list 3",
		},
	)
	for _, r := range peers {
		r.finish(t, "done", "private-finder-text")
	}
	m := p.next(t, "Reviewer", "materiality")
	for _, part := range []string{"findings", "work"} {
		view := m.run(t, fields{"tool": "delivery_inspect", "input": fields{"designId": "list", "part": part}}, true)
		if strings.Contains(view, "persistence") || strings.Contains(view, "private-finder-text") {
			t.Fatal("Discovery leaked to Materiality", view)
		}
	}
	index := m.run(
		t,
		fields{"tool": "delivery_inspect", "input": fields{"designId": "list", "part": "observations"}},
		true,
	)
	detail := m.run(
		t,
		fields{
			"tool":  "delivery_inspect",
			"input": fields{"designId": "list", "part": "observations", "id": "author-proof"},
		},
		true,
	)
	if !strings.Contains(index, "author-proof") || !strings.Contains(detail, "[null]") ||
		!strings.Contains(detail, "manifest") {
		t.Fatal(index, detail)
	}
	if !strings.Contains(m.Prompt, "[null]") || !strings.Contains(m.Prompt, "recurring cost") {
		t.Fatal(m.Prompt)
	}
	s := p.inspect(t, 0).Design
	if len(s.Findings) != 3 || s.Findings[0].Claim.GetRating().GetImpact() != 3 ||
		s.Findings[1].DuplicateOf != "first" ||
		s.Findings[2].DuplicateOf != "" {
		t.Fatal(s.Findings)
	}
	id := s.Findings[0].Id
	m.act(
		t,
		"weigh",
		"verdict",
		fields{
			"finding":  id,
			"rating":   reviewRating(),
			"result":   "correct",
			"expected": "render an empty array",
			"evidence": "private-impact",
		},
	)
	m.act(
		t,
		"weigh-pop",
		"verdict",
		fields{
			"finding":  "pop",
			"rating":   reviewRating(),
			"result":   "correct",
			"expected": "keep populated values",
			"evidence": "private-reach",
		},
	)
	m.finish(t, "done", "private-assessment")
	clearCorrections(t, p, "render an empty array", "keep populated values")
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
		"discovery":   5,
		"materiality": 1,
		"scope":       2,
		"correction":  1,
		"closure":     1,
	}
	if interrupted {
		r.finish(t, "inconclusive", "lost test evidence")
		d := p.next(t, "Director", "Review incomplete")
		d.act(
			t,
			"risk",
			"discovery",
			fields{"candidate": "fixed", "risk": "Corrected empty and nonempty cases lacked retest evidence"},
		)
		d.finish(t, "done", "authorized")
		p.returned(t, d.Session)
		r = p.next(t, "Reviewer", "closure")

		wantWork["closure"]++
	}
	for _, want := range []string{rev, fixed, id, "affected interactions", "Empty list produces"} {
		if !strings.Contains(r.Prompt, want) {
			t.Fatal(r.Prompt)
		}
	}
	r.act(t, "resolved", "verdict", fields{"finding": id, "result": "fixed", "evidence": "./list prints []"})
	r.act(t, "resolved-pop", "verdict", fields{"finding": "pop", "result": "fixed", "evidence": "./list 3 prints [3]"})
	r.finish(t, "accepted", "Checked fix and populated case")
	s = p.fulfill(t, p.ship(t))
	reviewWork(t, p, s, wantWork)
	if len(s.Reviews) != wantWork["closure"]+1 || len(s.Candidates[0].Checks) != 0 || len(s.Candidates[1].Checks) != 0 {
		t.Fatal(s)
	}
}

func TestBoundedNoDeadline(t *testing.T) {
	p := boundedProject(t)
	driver := newClockDriver(t)
	p.env = clockEnv(p.env, driver)
	daemon := p.startVadad(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	peers := wave(t, p, p.repair(t))
	peers[0].finish(t, "blocked", "Missing baseline behavior for empty output")
	p.returned(t, peers[0].Session)
	if err := driver.Advance(2 * time.Hour); err != nil {
		t.Fatal(err)
	}
	for _, peer := range peers[1:] {
		peer.finish(t, "done", "verified")
	}
	judge := p.next(t, "Reviewer", "materiality")
	judge.act(t, "covered", "verdict", fields{
		"finding": "coverage/" + peers[0].Session, "result": "dismiss",
		"evidence": "The empty list example demonstrates the required output", "rating": reviewRating(),
	})
	judge.finish(t, "done", "independent verification")
	reviewWork(t, p, p.fulfill(t, p.ship(t)), map[string]int{"discovery": 5, "materiality": 1})
}

func TestBoundedRecovery(t *testing.T) {
	p := boundedProject(t)
	daemon := p.startVadad(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	rev := p.repair(t)
	peers := wave(t, p, rev)
	peers[0].finish(t, "done", "empty example holds")
	before := p.returned(t, peers[0].Session).Reviews[0]
	wantExit(t, daemon.stop(t), 0)
	daemon = p.startVadad(t, true)
	peers[1].finish(t, "blocked", "missing required evidence")
	for _, r := range peers[2:] {
		r.finish(t, "done", "checks hold")
	}
	assessGap := func(peer *deliveryPeer) {
		t.Helper()
		judge := p.next(t, "Reviewer", "materiality")
		key := "coverage/" + peer.Session
		if !strings.Contains(judge.Prompt, key) || !strings.Contains(judge.Prompt, "missing") {
			t.Fatal("missing assignment evidence", judge.Prompt)
		}
		judge.act(
			t,
			"assess-"+peer.Session,
			"verdict",
			fields{
				"finding":  key,
				"result":   "gap",
				"evidence": "concurrent output unverified",
				"rating":   reviewRating(),
			},
		)
		judge.finish(t, "done", "Still missing concurrent output evidence")
	}
	assessGap(peers[1])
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
	retry := p.next(t, "Reviewer", "discovery")
	if !strings.Contains(retry.Prompt, rev) ||
		!strings.Contains(retry.Prompt, "required evidence absent for concurrent output") {
		t.Fatal("missing focused recovery context", retry.Prompt)
	}
	retry.finish(t, "blocked", "still missing")
	assessGap(retry)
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
	reviewWork(t, p, s, map[string]int{"discovery": 6, "materiality": 2})
	if len(s.Reviews) != 2 || s.Reviews[1].Remaining != 0 ||
		s.Reviews[1].Deadline != 0 ||
		len(s.Releases) > 0 {
		t.Fatal(s)
	}
}

func TestBoundedSupersession(t *testing.T) {
	p := boundedProject(t)
	daemon := p.startVadad(t, true)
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
	reviewWork(t, p, p.inspect(t, 0).Design, map[string]int{"discovery": 5})
}

func TestBoundedLegacyLimits(t *testing.T) {
	p := boundedProject(t)
	daemon := p.startVadad(t, true)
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
	p.next(t, "Reviewer", "materiality").finish(t, "done", "reviewed")
	p.next(t, "Director", "accepted")
	reviewWork(t, p, p.inspect(t, 0).Design, map[string]int{"discovery": 5, "materiality": 1})
}

func TestBoundedAssembly(t *testing.T)      { boundedAssembly(t, false) }
func TestBoundedMixedAssembly(t *testing.T) { boundedAssembly(t, true) }
func boundedAssembly(t *testing.T, mixed bool) {
	t.Helper()
	p := boundedProject(t)
	daemon := p.startVadad(t, true)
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
	a.notice(t, b.Session, rev)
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
		fields{
			"rating":    reviewRating(),
			"failure":   "wire incompatible with list",
			"anchor":    "wire",
			"reproduce": "cat wire",
		},
	)
	if mixed {
		peers[1].act(
			t,
			"list-format",
			"claim",
			fields{
				"rating":    reviewRating(),
				"failure":   "list output misses wire",
				"anchor":    "list",
				"reproduce": "./list",
			},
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
		v := fields{
			"finding":  id,
			"rating":   reviewRating(),
			"result":   "correct",
			"expected": "agree on " + id,
			"evidence": "incompatible",
		}
		if id == "wire-format" {
			v["change"] = "wire"
		}
		m.act(t, "block-"+id, "verdict", v)
	}
	m.finish(t, "done", "incompatible")
	clearCorrections(t, p, "agree on wire-format")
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

func TestReviewInterfacePlanning(t *testing.T)          { reviewInterface(t, false) }
func TestReviewInterfacePlanningUncovered(t *testing.T) { reviewInterface(t, true) }

func reviewInterface(t *testing.T, extra bool) {
	t.Helper()
	p := boundedProject(t)
	daemon := p.startVadad(t, true)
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
	count := 10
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
	if len(s.Reviews[0].Assignments) != count+1 || targeted != count-10 {
		t.Fatal("wrong assignments", s.Reviews[0].Assignments, targeted)
	}
	for _, r := range peers {
		r.finish(t, "done", "checked both interfaces")
	}
	p.next(t, "Reviewer", "materiality").finish(t, "done", "interactions covered")
	p.next(t, "Director", "accepted")
	reviewWork(t, p, p.inspect(t, 0).Design, map[string]int{"mapping": 1, "discovery": count, "materiality": 1})
}

func TestBoundedExperiment(t *testing.T)    { boundedExperiment(t, "dismiss") }
func TestDisputedAssessment(t *testing.T)   { boundedExperiment(t, "correct") }
func TestBoundedExperimentGap(t *testing.T) { boundedExperiment(t, "gap") }

func boundedExperiment(t *testing.T, outcome string) {
	t.Helper()
	p := boundedProject(t)
	daemon := p.startVadad(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	peers := wave(t, p, p.repair(t))
	for n, id := range []string{"first", "variant", "other", "advice"} {
		peers[n].act(
			t,
			id,
			"claim",
			fields{"rating": reviewRating(), "failure": id, "anchor": "list", "reproduce": "./list"},
		)
		peers[n].finish(t, "done", "source trace")
	}
	peers[4].finish(t, "done", "covered")
	m := p.next(t, "Reviewer", "materiality")
	for _, id := range []string{"first", "variant", "other", "advice"} {
		item := fields{
			"rating":   reviewRating(),
			"finding":  id,
			"result":   "observe",
			"evidence": "measure rendering and trailing newline",
		}
		if id == "variant" {
			item["sameAs"] = "first"
		}
		if id == "other" {
			item["result"] = "investigate"
			item["evidence"] = "Trace the newline path"
		}
		if id == "advice" {
			item["result"] = "dismiss"
		}
		m.act(t, "impact-"+id, "verdict", item)
	}
	m.finish(t, "done", "two material questions")
	{
		v := p.next(t, "Reviewer", "verification")
		id := "other"
		if !strings.Contains(v.Prompt, "Trace the newline path") || strings.Contains(v.Prompt, "ID first ") {
			t.Fatal(v.Prompt)
		}
		v.act(
			t,
			"question-"+id,
			"verdict",
			fields{
				"finding":  id,
				"result":   "observe",
				"evidence": "Measure actual rendering for empty input and check trailing newline.",
			},
		)
		v.finish(t, "done", "needs measurement")
	}
	e := p.next(t, "Reviewer", "experiment")
	e.run(
		t,
		fields{
			"tool": "delivery_act",
			"input": fields{
				"operationId": "invent",
				"designId":    "list",
				"generation":  1,
				"verdict":     fields{"finding": "first", "result": "observed", "evidence": "green"},
			},
		},
		false,
	)
	receipt := e.example(t, "measure", []string{"./list"}, 0, "[]")
	for _, id := range []string{"first", "other"} {
		e.act(t, "measured-"+id, "verdict", fields{"finding": id, "result": "observed", "evidence": receipt})
	}
	e.finish(t, "done", "one measurement")
	a := p.next(t, "Reviewer", "assessment")
	result := a.run(
		t,
		fields{"tool": "delivery_inspect", "input": fields{"designId": "list", "part": "observations"}},
		true,
	)
	if !strings.Contains(result, "measure") || !strings.Contains(result, "green") {
		t.Fatal(result)
	}
	for _, id := range []string{"first", "other"} {
		v := fields{"finding": id, "rating": reviewRating(), "result": outcome, "evidence": "measure"}
		if outcome == "correct" {
			v["expected"] = "require confirmation for " + id
		}
		a.act(t, "resolve-"+id, "verdict", v)
	}
	a.finish(t, "done", "adjudicated")
	work := map[string]int{
		"discovery":    5,
		"materiality":  1,
		"verification": 1,
		"experiment":   1,
		"assessment":   1,
	}
	if outcome == "correct" {
		disputeAssessment(t, p)
		work["scope"], work["arbitration"] = 2, 1
	}
	if outcome == "gap" {
		p.next(t, "Director", "Review incomplete")
		reviewWork(t, p, p.inspect(t, 0).Design, work)
		return
	}
	reviewWork(t, p, p.fulfill(t, p.ship(t)), work)
}

func TestConvergencePackets(t *testing.T) {
	p := boundedProject(t)
	daemon := p.startVadad(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	a := p.agreement()
	if code, body := p.request(t, "Agree", a); code != 200 {
		t.Fatal(body)
	}
	d := p.next(t, "Director", "agreement")
	d.act(t, "commission", "commission", orderedChange("render", "."))
	d.finish(t, "done", "commissioned")
	e := p.next(t, "Engineer", "commission")
	rev := e.commit(t, "echo '# untouched-marker' >>list")
	e.act(t, "submit", "submit", fields{"id": "first"})
	e.finish(t, "ready", "combined")
	peers := wave(t, p, rev)
	peers[0].act(
		t,
		"bad",
		"claim",
		fields{"rating": reviewRating(), "failure": "bad", "anchor": "list", "reproduce": "empty"},
	)
	for _, r := range peers {
		r.finish(t, "done", "covered")
	}
	m := p.next(t, "Reviewer", "materiality")
	m.act(
		t,
		"fix",
		"verdict",
		fields{
			"finding":  "bad",
			"rating":   reviewRating(),
			"result":   "correct",
			"expected": "handle both examples",
			"evidence": "missing cases",
		},
	)
	m.finish(t, "done", "correct")
	clearCorrections(t, p, "handle both examples")
	e = p.next(t, "Engineer", "correction")
	e.commit(t, `python3 - <<'PY'
for key in ('Alpha','Beta'):
    open(key+'.go','w').write('package demo\nfunc '+key+'(){\n'+('// '+key+'\n')*14000+'}\n')
PY`)
	e.act(t, "repaired", "submit", fields{"id": "repaired"})
	e.finish(t, "ready", "repaired")
	seen := map[string]bool{}
	var instructions string
	for range 2 {
		r := p.nextPacket(t, "Reviewer", "convergence", 180<<10)
		prefix, _, ok := strings.Cut(r.Prompt, "Evidence follows")
		if !ok || instructions != "" && prefix != instructions || strings.Contains(r.Prompt, "untouched-marker") {
			t.Fatal("convergence context or instructions")
		}
		instructions = prefix
		for _, key := range []string{"Alpha", "Beta"} {
			if strings.Contains(r.Prompt, "// "+key) {
				if seen[key] {
					t.Fatal("repeated group", key)
				}
				seen[key] = true
			}
		}
		r.finish(t, "done", "covered interaction")
	}
	lead := p.nextPacket(t, "Reviewer", "closure", 16000)
	if len(seen) != 2 || strings.Count(lead.Prompt, "covered interaction") != 2 ||
		strings.Contains(lead.Prompt, "// Alpha") {
		t.Fatal("incomplete or unbounded handoff")
	}
	lead.run(
		t,
		lead.action(
			"second-search",
			"discovery",
			fields{"candidate": "repaired", "risk": "new boundary", "groups": []int{0}},
		),
		false,
	)
	for _, name := range []string{"null", "zero"} {
		evidence := "still fails for " + name
		lead.act(t, "remaining-"+name, "verdict", fields{"finding": "bad", "result": "remaining", "evidence": evidence})
		lead.finish(t, "changes_requested", "repair the outstanding case")
		e = p.next(t, "Engineer", "correction")
		if !strings.Contains(e.Prompt, evidence) {
			t.Fatal("missing closure evidence", e.Prompt)
		}
		e.commit(t, "echo '# fixed "+name+"' >>list")
		e.act(t, "submit-"+name, "submit", fields{"id": "fix-" + name})
		e.finish(t, "ready", "corrected")
		lead = p.next(t, "Reviewer", "closure")
		if !strings.Contains(lead.Prompt, evidence) {
			t.Fatal("lost current counterexample", lead.Prompt)
		}
	}
	lead.act(t, "closed", "verdict", fields{"finding": "bad", "result": "fixed", "evidence": "confirmed both cases"})
	lead.run(
		t,
		lead.action(
			"relitigate",
			"verdict",
			fields{"finding": "bad", "result": "remaining", "evidence": "second opinion"},
		),
		false,
	)
	lead.finish(t, "accepted", "covered")
	p.next(t, "Director", "accepted")
}

func TestLargeDiscoveryDeclaration(t *testing.T) {
	p := boundedProject(t)
	prior := "package demo\nconst Removed = \"" + strings.Repeat("山", 70000) + "\""
	if err := os.WriteFile(filepath.Join(p.repo, "gone.go"), []byte(prior), 0600); err != nil {
		t.Fatal(err)
	}
	p.git(t, "add", "gone.go")
	p.git(t, "commit", "-qm", "old contract")
	p.base = p.git(t, "rev-parse", "HEAD")
	daemon := p.startVadad(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	if code, body := p.request(t, "Agree", p.agreement()); code != 200 {
		t.Fatal(body)
	}
	d := p.next(t, "Director", "agreement")
	d.act(t, "commission", "commission", orderedChange("render", "."))
	d.finish(t, "done", "commissioned")
	e := p.next(t, "Engineer", "commission")
	e.commit(t, `git rm gone.go
python3 - <<'PY'
open('large.go','w').write('package demo\nconst Big = "BEGINλ' + '🌲'*80000 + 'λEND"')
PY`)
	e.act(t, "submitted", "submit", fields{"id": "large"})
	e.finish(t, "ready", "large")
	planner := p.nextPacket(t, "Reviewer", "mapping", 16000)
	planner.finish(t, "done", `{"summary":"single declaration","investigations":[]}`)
	s := p.inspect(t, 0).Design
	groups := s.Reviews[0].Plan.Groups
	if len(groups) < 2 {
		t.Fatal("oversized declaration unsplit")
	}
	var trees, starts, ends int
	counts := map[string]int{}
	removed := map[string]int{}
	for range len(groups) * 5 {
		r := p.nextPacket(t, "Reviewer", "discovery", 230<<10)
		if strings.Contains(r.Prompt, "�") {
			t.Fatal("split multibyte code point")
		}
		trees += strings.Count(r.Prompt, "🌲")
		starts += strings.Count(r.Prompt, "BEGINλ")
		ends += strings.Count(r.Prompt, "λEND")
		_, scope, ok := strings.Cut(r.Prompt, "Independent read-only ")
		if !ok {
			t.Fatal("missing scope")
		}
		key, _, _ := strings.Cut(scope, ". No messaging")
		removed[key] += strings.Count(r.Prompt, "山")
		counts[key] += strings.Count(r.Prompt, "🌲")
		r.finish(t, "done", "checked")
	}
	if trees != 5*80000 || starts != 5 || ends != 5 || len(counts) != 5 {
		t.Fatal(trees, starts, ends, counts)
	}
	for key, n := range counts {
		if n != 80000 || removed[key] != 70000 {
			t.Fatal(key, n)
		}
	}
	p.next(t, "Reviewer", "materiality").finish(t, "done", "covered")
	p.next(t, "Director", "accepted")
}

func TestMaterialityParallelCorrections(t *testing.T) {
	p := boundedProject(t)
	daemon := p.startVadad(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	rev := e.commit(t, "echo true >example")
	e.act(t, "submit", "submit", fields{"id": "broken"})
	e.finish(t, "ready", "check both")
	peers := wave(t, p, rev)
	paths := []string{"list", "example"}
	for n, path := range paths {
		peers[n].act(
			t,
			path,
			"claim",
			fields{
				"failure":   "empty output unverified",
				"anchor":    path,
				"reproduce": "empty input",
				"rating":    reviewRating(),
			},
		)
	}
	for _, peer := range peers {
		peer.finish(t, "done", "covered")
	}
	m := p.next(t, "Reviewer", "materiality")
	for _, path := range paths {
		m.act(
			t,
			"route-"+path,
			"verdict",
			fields{
				"finding":  path,
				"result":   "correct",
				"rating":   reviewRating(),
				"expected": "verify empty output for " + path,
				"evidence": "null output",
				"owned":    []string{path},
			},
		)
	}
	m.finish(t, "done", "two disjoint fixes")
	clearCorrections(t, p, "verify empty output for list", "verify empty output for example")
	// All three can start in any order. Nobody returns before the last launch.
	workers := map[string]*deliveryPeer{}
	for range 3 {
		r := p.nextPacket(t, "", "", 9000)
		if strings.Contains(r.Prompt, "# Role: Engineer") {
			e = r
			continue
		}
		for _, path := range paths {
			if strings.Contains(r.Prompt, "Title: Correction "+path) {
				workers[path] = r
			}
		}
	}
	if len(workers) != 2 || workers["list"].Cwd == workers["example"].Cwd ||
		!strings.Contains(e.Prompt, "Correction list") ||
		!strings.Contains(e.Prompt, "Correction example") {
		t.Fatal("missing parallel corrections", e.Prompt)
	}
	for _, path := range paths {
		w := workers[path]
		script := `sed -i 's/:-null/-/' list`
		if path == "example" {
			script = `echo 'test "$(./list)" = "[]"' >example`
		}
		head := w.commit(t, script)
		w.finish(t, "done", "fixed "+path)
		p.returned(t, w.Session)
		e.notice(t, w.Session, "assignment returned", head)
		routingMerge(t, e, head)
	}
	e.example(t, "combined", []string{"sh", "example"}, 0, "")
	e.act(t, "corrected", "submit", fields{"id": "fixed"})
	e.finish(t, "ready", "integrated")
	lead := p.next(t, "Reviewer", "closure")
	for _, path := range paths {
		lead.act(
			t,
			"close-"+path,
			"verdict",
			fields{"finding": path, "result": "fixed", "evidence": "empty case handled"},
		)
	}
	lead.finish(t, "accepted", "resolved")
	p.fulfill(t, p.ship(t))
}

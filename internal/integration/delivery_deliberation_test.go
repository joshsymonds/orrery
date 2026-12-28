package integration_test

import (
	"path/filepath"
	"strings"
	"testing"
)

// Scripted peers exercise handoffs and authority. Their judgments are fixture data.
func TestConversationDeliberation(t *testing.T) {
	p := newDeliveryProject(t)
	stepReadoptWrite(
		t,
		filepath.Join(p.root, "config", "orrery", "role-definitions.toml"),
		"[astra-high]\nharness = \"claude\"\n",
	)
	stepReadoptWrite(t, filepath.Join(p.repo, "README.md"), "Installation is per host.\n")
	p.git(t, "add", "README.md")
	p.git(t, "commit", "-qm", "Describe installation")
	p.base = p.git(t, "rev-parse", "HEAD")
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	const request = "I want to go to bed and wake up to a deployed list command."
	const fact = "Installation is per host."
	const permission = "Steelman the draft, no implementation."
	const extra = "operator primes each release"
	const positive = "Sleep through two successful releases"
	const negative = "Every release needs manual operator preparation"
	const reuse = "check covers empty and populated output. After two unattended releases, check the installed ./list 3 in that same launch."
	d := p.conversation(t, request)
	draft := p.proposal("list", "DRAFT", request)
	draft["intent"] = "Director proposal: " + extra
	if got := submitDesigns(t, d, draft); strings.Contains(got, "refusal") {
		t.Fatal(got)
	}
	say := func(words string) {
		t.Helper()
		wantExit(t, p.orrery(t, "session", "say", d.Session, words), 0)
		if got := d.run(t, fields{"notice": true}, true); !strings.Contains(got, words) {
			t.Fatal(got)
		}
	}
	say(permission)
	review := fields{
		"operationId":      "challenge",
		"designId":         "list",
		"expectedDraft":    "record-list",
		"decision":         "DESIGN_DECISION_DRAFT",
		"ownerInstruction": permission,
		"review":           fields{"ownerWords": []string{extra}},
	}
	if got := submitDesigns(t, d, review); !strings.Contains(got, "refusal") {
		t.Fatal("Director intent passed as owner words", got)
	}
	review["review"] = fields{
		"ownerWords":   []string{request},
		"projectFacts": []fields{{"path": "README.md", "quote": fact}},
	}
	receipt := d.run(t, fields{"mcp": "delivery_submit", "input": fields{"designs": []fields{review}}}, true)
	if strings.Contains(receipt, "refusal") {
		t.Fatal(receipt)
	}
	// All six must be dispatched before a single handoff.
	peers := map[string]*deliveryPeer{}
	for range 6 {
		r := p.next(t, "Reviewer", "discovery")
		r.generation = 0
		for _, scope := range []string{"steelman", "rigidity", "security", "performance", "test parsimony", "independent acceptance"} {
			if strings.Contains(r.Prompt, "Independent read-only "+scope) {
				peers[scope] = r
			}
		}
		if !strings.Contains(r.Prompt, fact) || !strings.Contains(r.Prompt, request) ||
			!strings.Contains(r.Prompt, p.base) ||
			strings.Contains(r.Prompt, permission) {
			t.Fatal(r.Prompt)
		}
	}
	if len(peers) != 6 {
		t.Fatal(peers)
	}
	read := func(peer *deliveryPeer, part, id string, pass bool) string {
		t.Helper()
		return peer.run(
			t,
			fields{"tool": "delivery_inspect", "input": fields{"designId": "list", "part": part, "id": id}},
			pass,
		)
	}
	for scope, r := range peers {
		if strings.Contains(r.Prompt, extra) == (scope == "independent acceptance") {
			t.Fatal(scope, r.Prompt)
		}
	}
	a := peers["independent acceptance"]
	for _, part := range []string{"source", "search", "agreement", "history", "work", "deliberation", "findings"} {
		read(a, part, "check", false)
	}
	test := peers["test parsimony"]
	if got := read(test, "source", "check", true); !strings.Contains(got, "./list 3") {
		t.Fatal(got)
	}
	test.run(t, test.action("no", "capture", fields{"argv": []string{"./check"}}), false)
	packet := test.action("fixture", "finding", fields{"text": reuse})
	delete(packet, "tool")
	packet["mcp"] = "delivery_act"
	test.run(t, packet, true)
	peers["rigidity"].act(t, "prep", "finding", fields{"text": negative})
	a.act(t, "sleep", "finding", fields{"text": positive})
	wantExit(t, daemon.stop(t), 0)
	daemon = p.startOrreryd(t, true)
	if got := submitDesigns(t, d, review); got != receipt {
		t.Fatal(got)
	}
	for scope, r := range peers {
		if scope == "steelman" {
			r.send(t, fields{"die": true})
			continue
		}
		if scope == "performance" {
			r.finish(t, "blocked", "No load history")
			continue
		}
		r.finish(t, "done", "No other concerns")
	}
	wait := func() string {
		t.Helper()
		return d.run(
			t,
			fields{
				"tool":  "delivery_inspect",
				"input": fields{"designId": "list", "part": "deliberation", "await": true},
			},
			true,
		)
	}
	got := wait()
	for _, want := range []string{negative, positive, reuse, "No load history", "fault"} {
		if !strings.Contains(got, want) {
			t.Fatal(got)
		}
	}
	revised := p.proposal("list", "DRAFT", permission)
	revised["operationId"] = "revision"
	revised["expectedDraft"] = "challenge"
	revised["intent"] = "Unattended deployment"
	revised["synthesis"] = fields{
		"summary": "The draft required manual preparation. Remove it.",
		"extras":  extra,
		"closure": true,
		"resolutions": []fields{
			{"finding": "prep", "result": "adopt", "blueprint": "empty", "unacceptable": negative},
			{"finding": "sleep", "result": "adopt", "blueprint": "empty", "acceptance": positive},
			{"finding": "fixture", "result": "adopt", "blueprint": "empty", "reuse": reuse},
		},
	}
	result := submitDesigns(t, d, revised)
	if strings.Contains(result, "refusal") {
		t.Fatal(result)
	}
	c := p.next(t, "Reviewer", "closure")
	c.generation = 0
	c.run(t, c.action("more", "finding", fields{"text": "another search"}), false)
	c.finish(t, "blocked", "First installation still unclear")
	if got = wait(); !strings.Contains(got, "First installation still unclear") ||
		!strings.Contains(got, "Things you did not ask for") {
		t.Fatal(got)
	}
	if index := read(
		d,
		"index",
		"",
		true,
	); !strings.Contains(index, "Things you did not ask for") ||
		strings.Contains(index, "resolutions") {
		t.Fatal(index)
	}
	if again := submitDesigns(t, d, revised); again != result {
		t.Fatal(again)
	}
	if s := p.inspect(t, 0).Design; s.Generation != 0 || len(s.Invocations) != len(peers)+1 || len(s.Agreements) != 0 {
		t.Fatal(s)
	}
	const start = "First installation is fine. Agree and start this revision."
	say(start)
	if got = submitDesigns(
		t,
		d,
		fields{
			"designId":         "list",
			"operationId":      "start",
			"expectedDraft":    "revision",
			"decision":         "DESIGN_DECISION_START",
			"ownerInstruction": start,
		},
	); !strings.Contains(
		got,
		"EXECUTION_INTENT_ACTIVE",
	) {
		t.Fatal(got)
	}
	if text := d.run(t, fields{"notice": true}, true); !strings.Contains(text, "Design list, generation 1") {
		t.Fatal(text)
	}
	d.design, d.generation = "list", 1
	d.act(t, "commission", "commission", orderedChange("render", "list"))
	e := p.next(t, "Engineer", "commission")
	if !strings.Contains(e.Prompt, reuse) || !strings.Contains(e.Prompt, negative) {
		t.Fatal(e.Prompt)
	}
	e.commit(t, repairList)
	e.act(t, "submit", "submit", fields{"id": "fixed"})
	e.finish(t, "ready", "repaired")
	for _, r := range wave(t, p, p.base) {
		if !strings.Contains(r.Prompt, negative) || !strings.Contains(r.Prompt, positive) ||
			!strings.Contains(r.Prompt, reuse) {
			t.Fatal(r.Prompt)
		}
	}
}

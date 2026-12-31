package integration_test

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/vada/internal/waittest"
)

func (p *deliveryProject) conversation(t *testing.T, prompt string) *deliveryPeer {
	t.Helper()
	return p.startedConversation(t, p.start(t, p.repo, prompt))
}

func (p *deliveryProject) startedConversation(t *testing.T, id string) *deliveryPeer {
	t.Helper()
	guard, stop := waittest.Guard(t)
	defer stop()
	select {
	case conn := <-p.requests:
		t.Cleanup(func() { conn.Close() })
		d := &deliveryPeer{in: json.NewDecoder(conn), out: json.NewEncoder(conn)}
		if err := d.in.Decode(d); err != nil || d.Session != id {
			t.Fatalf("expected conversation %s: %+v %v", id, d, err)
		}
		return d
	case <-guard:
		t.Fatal("no conversation")
	}
	return nil
}

func (p *deliveryProject) proposal(id, mode, words string) fields {
	return fields{"operationId": "record-" + id, "designId": id, "intent": "Render lists as JSON",
		"decision": "DESIGN_DECISION_" + mode, "ownerInstruction": words, "repository": p.repo, "base": p.base,
		"blueprints": []fields{{"id": "empty", "expected": "list prints []"}}}
}

func submitDesigns(t *testing.T, d *deliveryPeer, items ...fields) string {
	t.Helper()
	return d.run(t, fields{"tool": "delivery_submit", "input": fields{"designs": items}}, true)
}

func TestConversationDelivery(t *testing.T) {
	p := newDeliveryProject(t)
	stepReadoptWrite(
		t,
		filepath.Join(p.root, "config", "vada", "role-definitions.toml"),
		"[astra-high]\nharness = \"claude\"\n",
	)
	startDaemon, _ := portableController(t, p, p.destinationWithDefault(t, "destination"))
	daemon := startDaemon()
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	const words = "Agree list without starting work and save second as a draft."
	localConversation := func() *deliveryPeer {
		t.Helper()
		out := p.vada(t, "session", "start", "--host", testHost, p.repo, words)
		wantExit(t, out, 0)
		return p.startedConversation(t, strings.TrimSpace(out.stdout))
	}
	d := localConversation()
	a, b := p.proposal("list", "AGREE", words), p.proposal("second", "DRAFT", words)
	bad := p.proposal("foreign", "START", "start everything")
	got := submitDesigns(t, d, a, b, bad)
	if !strings.Contains(got, "DESIGN_DECISION_AGREE") || !strings.Contains(got, "DESIGN_DECISION_DRAFT") ||
		!strings.Contains(got, "refusal") {
		t.Fatal(got)
	}
	// The owner can explicitly place a draft before agreement.
	checkDraft := func(host, reason string) {
		t.Helper()
		s := p.design(t, "second")
		if s.Draft == nil || s.Generation != 0 || len(s.Invocations) != 0 ||
			s.Placement.GetHost() != host || s.Placement.GetReason() != reason {
			t.Fatalf("want idle draft second on %s (%s), got %v", host, reason, s)
		}
	}
	checkDraft("destination", "hosts.toml default")
	move := p.vada(t, "delivery", "move", "second", "--host", testHost)
	wantExit(t, move, 0)
	s := p.inspect(t, 0).Design
	if s.Generation != 1 || s.Agreements[0].AuthorizeWork || len(s.Invocations) != 0 ||
		s.History[0].Actor != d.Session {
		t.Fatal("agreement must be attributed and paused", s)
	}
	read := fields{"tool": "delivery_inspect", "input": fields{"designId": "second", "part": "agreement"}}
	if body := d.run(t, read, true); !strings.Contains(body, "draft") || strings.Contains(body, "agreements") {
		t.Fatal(body)
	}
	if code, _ := p.request(t, "Inspect", fields{"designId": "foreign"}); code == 200 {
		t.Fatal("invented owner instruction succeeded")
	}
	duplicate := fields{
		"operationId":        "changed",
		"designId":           "list",
		"expectedGeneration": 1,
		"decision":           "DESIGN_DECISION_START",
		"ownerInstruction":   words,
	}
	if result := submitDesigns(t, d, duplicate); !strings.Contains(result, "refusal") {
		t.Error("same message authorized another decision", result)
	}
	other := localConversation()
	other.run(t, read, false)
	list := fields{"tool": "delivery_inspect"}
	if ids := d.run(t, list, true); !strings.Contains(ids, `["list","second"]`) {
		t.Fatal(ids)
	}
	if ids := other.run(t, list, true); ids != "{}" {
		t.Fatal(ids)
	}
	a["intent"] = "Different"
	if result := submitDesigns(t, d, a); !strings.Contains(result, "refusal") {
		t.Fatal(result)
	}
	a["intent"] = "Render lists as JSON"
	if result := submitDesigns(t, other, b); !strings.Contains(result, "refusal") {
		t.Fatal(result)
	}
	wantExit(t, daemon.stop(t), 0)
	daemon = startDaemon()
	checkDraft(testHost, "Owner move")
	if again := submitDesigns(t, d, a, b, bad); got != again {
		t.Fatalf("replay %s != %s", again, got)
	}
	const start = "Start work on second only."
	wantExit(t, p.vada(t, "session", "say", d.Session, start), 0)
	if text := d.run(t, fields{"notice": true}, true); !strings.Contains(text, start) {
		t.Fatal(text)
	}
	begin := fields{
		"operationId":      "start",
		"designId":         "second",
		"expectedDraft":    "record-second",
		"ownerInstruction": start,
		"decision":         "DESIGN_DECISION_START",
	}
	begin["expectedDraft"] = "old"
	if result := submitDesigns(t, d, begin); !strings.Contains(result, "refusal") {
		t.Fatal(result)
	}
	begin["expectedDraft"] = "record-second"
	if result := submitDesigns(t, d, begin); !strings.Contains(result, "EXECUTION_INTENT_ACTIVE") {
		t.Fatal(result)
	}
	if code, body := p.request(
		t,
		"Inspect",
		fields{"designId": "second"},
	); code != 200 || strings.Contains(body, "invocations") ||
		!strings.Contains(body, `"directorSession":"`+d.Session+`"`) {
		t.Fatalf("conversation should direct without a separate invocation: %s", body)
	}
	if text := d.run(t, fields{"notice": true}, true); !strings.Contains(text, "Design second, generation 1") {
		t.Fatal(text)
	}
	d.design, d.generation = "second", 1
	d.act(t, "read-agreement", "acknowledge", "notice-1")
	wantExit(t, daemon.stop(t), 0)
	daemon = startDaemon()
	action := d.action("change", "commission", orderedChange("render", "example"))
	other.run(t, action, false)
	d.run(t, action, true)
	e := p.next(t, "Engineer", "commission")
	e.design = d.design
	e.act(t, "ask", "ask", fields{"event": "format", "detail": "Is empty output JSON?"})
	if text := d.run(t, fields{"notice": true}, true); !strings.Contains(text, "Is empty output JSON?") {
		t.Fatal(text)
	}
	d.act(t, "reply", "answer", fields{"event": "format", "detail": "Use []"})
	if text := e.run(t, fields{"notice": true}, true); !strings.Contains(text, "Use []") {
		t.Fatal(text)
	}
	if s = p.inspect(t, 0).Design; len(s.Invocations) != 0 {
		t.Fatal(s)
	}
}

func TestConversationDirector(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startVadad(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	a := p.agreement()
	a["authorizeWork"] = false
	delete(a, "artifact")
	delete(a, "destinations")
	if code, b := p.request(t, "Agree", a); code != 200 {
		t.Fatal(b)
	}
	const text = "Prepare the draft and start work on this Design now."
	p.control(t, "ask", "message", text)
	d := p.next(t, "Director", "owner message")
	if got := submitDesigns(t, d, fields{
		"operationId": "draft", "designId": "list", "decision": "DESIGN_DECISION_DRAFT",
		"ownerInstruction": text, "expectedGeneration": 1,
	}); strings.Contains(got, "refusal") {
		t.Fatal(got)
	}
	request := fields{
		"operationId":        "start",
		"designId":           "list",
		"decision":           "DESIGN_DECISION_START",
		"ownerInstruction":   text,
		"expectedDraft":      "draft",
		"expectedGeneration": 1,
	}
	if got := submitDesigns(t, d, request); !strings.Contains(got, "EXECUTION_INTENT_ACTIVE") {
		t.Fatal(got)
	}
	d.finish(t, "done", "Work authorized")
	next := p.next(t, "Director", "amendment")
	if next.Session != d.Session {
		t.Fatal("Director conversation changed")
	}
	if s := p.inspect(t, 0).Design; s.Generation != 2 || !s.Agreements[1].AuthorizeWork || len(s.Invocations) != 0 {
		t.Fatal(s)
	}
}

func TestConversationBatch(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startVadad(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	const words = "Submit all four for agreement without starting work. Keep notes as a draft."
	d := p.conversation(t, words)
	items := make([]fields, 0, 6)
	for _, id := range []string{"list", "search", "export", "import"} {
		items = append(items, p.proposal(id, "AGREE", words))
	}
	items = append(items, p.proposal("notes", "DRAFT", words))
	bad := p.proposal("bad", "START", "starting work")
	items = append(items, bad)
	result := submitDesigns(t, d, items...)
	if strings.Count(result, "DESIGN_DECISION_AGREE") != 4 || strings.Count(result, "refusal") != 1 ||
		strings.Count(result, "EXECUTION_INTENT_PAUSED") != 5 {
		t.Fatal(result)
	}
	for _, item := range items[:4] {
		code, body := p.request(t, "Inspect", fields{"designId": item["designId"]})
		if code != 200 || strings.Contains(body, "invocations") || !strings.Contains(body, "EXECUTION_INTENT_PAUSED") {
			t.Fatal(body)
		}
	}
	// A draft can be withdrawn without agreeing to it just to close it.
	control := fields{"designId": "notes", "operationId": "archive", "execution": "EXECUTION_INTENT_WITHDRAWN"}
	if code, body := p.request(t, "Control", control); code != 200 {
		t.Fatal(body)
	}
	if list := d.run(t, fields{"tool": "delivery_inspect"}, true); strings.Contains(list, "notes") {
		t.Fatal(list)
	}
}

func TestDeliveryPrivateDirector(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startVadad(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	a := p.agreement()
	a["directorSession"] = "d311beefb00000000000000000000000"
	if code, _ := p.request(t, "Agree", a); code == 200 {
		t.Fatal("accepted a worker as Director")
	}
	a["directorSession"] = ""
	p.agreed(t, a)
	s := p.inspect(t, 0).Design
	if s.DirectorSession != "" || len(s.Invocations) != 0 || len(s.Notices) != 1 || s.Notices[0].Recipient != "owner" {
		t.Fatal("unbound agreement did not reach the owner", s)
	}
	d := p.conversation(t, "Take responsibility for list.")
	p.control(t, "bind", "directorSession", d.Session)
	d.notice(t, "Director transferred")
	if s = p.inspect(t, 0).Design; s.DirectorSession != d.Session || len(s.Invocations) != 0 || s.Generation != 1 {
		t.Fatal("attach changed work", s)
	}
}

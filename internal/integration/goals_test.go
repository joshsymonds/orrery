package integration_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/cli"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

func TestGoalConversation(t *testing.T) {
	t.Parallel()
	p := newPeerProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	const words = "Keep testing the parser for two hours"
	d := p.conversation(t, words)
	id := d.Session
	set := fields{"objective": "test parser", "duration": "2h", "operationId": "set", "ownerInstruction": "forged"}
	d.run(t, fields{"tool": "goal_set", "input": set}, false)
	set["ownerInstruction"] = words
	for range 2 {
		d.run(t, fields{"tool": "goal_set", "input": set}, true)
	}
	d.run(
		t,
		fields{"tool": "goal_control", "input": fields{"operationId": "expand", "action": "extend", "duration": "4h"}},
		false,
	)
	d.run(t, fields{"tool": "goal_get", "input": fields{"session": "other"}}, false)
	for i := range 11 {
		d.run(
			t,
			fields{
				"tool":  "goal_update",
				"input": fields{"operationId": string(rune('a' + i)), "progress": strings.Repeat("x", i+1)},
			},
			true,
		)
		d.send(t, fields{"prose": "I'm finished"})
		guard, stop := waittest.Guard(t)
		select {
		case c := <-p.requests:
			t.Cleanup(func() { c.Close() })
			d = &deliveryPeer{in: json.NewDecoder(c), out: json.NewEncoder(c)}
			if err := d.in.Decode(d); err != nil || d.Session != id || !strings.Contains(d.Prompt, "test parser") {
				t.Fatalf("wrong continuation %+v %v", d, err)
			}
		case <-guard:
			t.Fatalf("missing continuation %d", i+1)
		}
		stop()
	}
	d.run(t, fields{"tool": "goal_update", "input": fields{"operationId": "empty", "status": "complete"}}, false)
	d.run(
		t,
		fields{
			"tool":  "goal_update",
			"input": fields{"operationId": "done", "status": "complete", "evidence": "12 cases passed"},
		},
		true,
	)
	d.send(t, fields{"prose": "finished"})
	p.assertGoalTurns(t, 12)
}

func TestGoalOwner(t *testing.T) {
	t.Parallel()
	p := newPeerProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	out := p.orrery(t, "session", "start", "--goal", "inspect parser", "--duration", "2h", p.repo, "start")
	wantExit(t, out, 0)
	id := strings.TrimSpace(out.stdout)
	d := p.goalPeer(t)
	if d.Session != id {
		t.Fatal(d.Session)
	}
	for _, verb := range []string{"pause", "get", "resume", "cancel"} {
		out = p.orrery(t, "goal", verb, id)
		wantExit(t, out, 0)
		if !strings.Contains(out.stdout, "inspect parser") {
			t.Fatal(out)
		}
	}
	d.send(t, fields{"prose": "stopped"})
}

func (p *deliveryProject) goalPeer(t *testing.T) *deliveryPeer {
	t.Helper()
	guard, stop := waittest.Guard(t)
	defer stop()
	select {
	case c := <-p.requests:
		t.Cleanup(func() { c.Close() })
		d := &deliveryPeer{in: json.NewDecoder(c), out: json.NewEncoder(c)}
		if err := d.in.Decode(d); err != nil {
			t.Fatal(err)
		}
		return d
	case <-guard:
		t.Fatal("missing goal turn")
	}
	return nil
}

func TestGoalStep(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	d := p.conversation(t, "commission")
	p.goalChild(t, d)
	child := p.goalPeer(t)
	child.send(t, fields{"prose": "done"})
	next := p.goalPeer(t)
	if next.Session != child.Session || !strings.Contains(next.Prompt, "investigate") {
		t.Fatal(next.Prompt)
	}
	next.run(
		t,
		fields{
			"tool":  "goal_update",
			"input": fields{"operationId": "finish", "status": "complete", "evidence": "passed"},
		},
		true,
	)
	next.send(t, fields{"return": fields{"status": "done", "result": "checked"}})
	waittest.Until(t, nil, "checked step return", func() bool {
		body := d.run(t, fields{"tool": "step_status", "input": fields{"id": child.Session}}, true)
		return strings.Contains(body, `"status":"done"`) && strings.Contains(body, `"ok":true`)
	})
}

func TestGoalSlash(t *testing.T) {
	t.Parallel()
	p := newPeerProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	d := p.conversation(t, "investigate")
	wantExit(t, p.orrery(t, "session", "say", d.Session, "/goal set test parsing"), 0)
	view := p.orrery(t, "goal", "get", d.Session)
	wantExit(t, view, 0)
	if !strings.Contains(view.stdout, "test parsing") {
		t.Fatal(view.stdout)
	}
	wantExit(t, p.orrery(t, "session", "say", d.Session, "/goal pause"), 0)
	d.send(t, fields{"prose": "stopped"})
	wantExit(t, daemon.stop(t), 0)
	daemon = p.startOrreryd(t, true)
	view = p.orrery(t, "goal", "get", d.Session)
	wantExit(t, view, 0)
	if !strings.Contains(view.stdout, "paused") {
		t.Fatal(view.stdout)
	}
}

func (p *deliveryProject) goalChild(t *testing.T, d *deliveryPeer) {
	t.Helper()
	p.goalGrant(t, d, 0, true)
}

func (p *deliveryProject) goalGrant(t *testing.T, d *deliveryPeer, tokens int, ok bool) {
	t.Helper()
	d.run(
		t,
		fields{
			"tool": "step_start",
			"input": fields{
				"agent": "example-peer",
				"schema": fields{
					"type":       "object",
					"properties": fields{"status": fields{"type": "string"}, "result": fields{"type": "string"}},
					"required":   []string{"status", "result"},
				},
				"workspace": p.repo,
				"prompt":    "check",
				"purpose":   "parser",
				"readOnly":  true,
				"goal":      fields{"objective": "investigate", "duration": "1h", "tokenBudget": tokens},
			},
		},
		ok,
	)
}

func (p *deliveryProject) assertGoalTurns(t *testing.T, want int) {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(p.root, "turns"))
	if err != nil || len(strings.Fields(string(body))) != want || len(p.requests) != 0 {
		t.Fatalf("want %d calls, saw %q, pending %d: %v", want, body, len(p.requests), err)
	}
}

func TestGoalWaitRestart(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	d := p.conversation(t, "commission")
	wantExit(t, p.orrery(t, "goal", "set", d.Session, "--duration", "2h", "parent objective"), 0)
	p.goalChild(t, d)
	child := p.goalPeer(t)
	wait := fields{
		"tool":  "goal_update",
		"input": fields{"operationId": "await", "status": "waiting", "dependency": child.Session},
	}
	for range 2 {
		d.run(t, wait, true)
	}
	d.send(t, fields{"prose": "waiting"})
	wantExit(t, daemon.stop(t), 0)
	daemon = p.startOrreryd(t, true)
	view := p.orrery(t, "goal", "get", d.Session)
	wantExit(t, view, 0)
	if !strings.Contains(view.stdout, "waiting") {
		t.Fatal(view.stdout)
	}
	p.assertGoalTurns(t, 2)
	child.run(
		t,
		fields{
			"tool":  "goal_update",
			"input": fields{"operationId": "done", "status": "complete", "evidence": "checked"},
		},
		true,
	)
	child.send(t, fields{"return": fields{"status": "done", "result": "ok"}})
	parent := p.goalPeer(t)
	if parent.Session != d.Session || !strings.Contains(parent.Prompt, child.Session) {
		t.Fatal(parent.Prompt)
	}
	parent.run(
		t,
		fields{
			"tool":  "goal_update",
			"input": fields{"operationId": "done", "status": "complete", "evidence": "child passed"},
		},
		true,
	)
	parent.send(t, fields{"prose": "done"})
	p.assertGoalTurns(t, 3)
}

func TestGoalEmpty(t *testing.T) {
	t.Parallel()
	p := newPeerProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	d := p.conversation(t, "test")
	wantExit(t, p.orrery(t, "goal", "set", d.Session, "objective"), 0)
	goals := enginev1connect.NewGoalsClient(p.client, cli.SessionBaseURL)
	args, err := json.Marshal(fields{"session": d.Session})
	if err != nil {
		t.Fatal(err)
	}
	readGoal := func() string {
		t.Helper()
		req := connect.NewRequest(&v1.ApplyGoalRequest{Tool: "goal_get", Arguments: string(args)})
		resp, err := goals.ApplyGoal(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		return resp.Msg.GetResult()
	}
	type snapshot struct {
		Status, Reason string
		Empty          int
	}
	decode := func(view string) snapshot {
		t.Helper()
		g := snapshot{Empty: -1}
		if err := json.Unmarshal([]byte(view), &g); err != nil {
			t.Fatalf("invalid Goal %q: %v", view, err)
		}
		return g
	}
	// The owner set this Goal during an ordinary turn. Only the following
	// three Goal turns count towards the empty-turn limit.
	for empty := range 3 {
		d.send(t, fields{"prose": ""})
		d = p.startedConversation(t, d.Session)
		var view string
		if empty == 0 {
			view = d.run(t, fields{"tool": "goal_get", "input": fields{}}, true)
		} else {
			view = readGoal()
		}
		if g := decode(view); g.Status != "active" || g.Empty != empty {
			t.Fatalf("want active Goal after %d empty Goal turns, got %s", empty, view)
		}
	}
	d.send(t, fields{"prose": ""})
	waittest.Until(t, nil, "goal stops on repeated empty turns", func() bool {
		return decode(readGoal()).Status == "blocked"
	})
	out := p.orrery(t, "goal", "get", d.Session)
	wantExit(t, out, 0)
	g := decode(out.stdout)
	if g.Status != "blocked" || g.Empty != 3 ||
		!regexp.MustCompile(`(?i)\b(no|without)\s+progress\b`).MatchString(g.Reason) {
		t.Fatal(g)
	}
	p.assertGoalTurns(t, 4)
}

func TestGoalLimit(t *testing.T) {
	t.Parallel()
	p := newPeerProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	d := p.conversation(t, "investigate")
	wantExit(t, p.orrery(t, "goal", "set", d.Session, "--token-budget", "100", "test"), 0)
	d.run(
		t,
		fields{
			"tool":  "goal_update",
			"input": fields{"operationId": "partial", "progress": "first case passed", "evidence": "case 1"},
		},
		true,
	)
	d.send(
		t,
		fields{
			"prose": "partial",
			"usage": fields{
				"input_tokens":                40,
				"cache_read_input_tokens":     30,
				"cache_creation_input_tokens": 10,
				"output_tokens":               20,
			},
		},
	)
	waittest.Until(t, nil, "goal token bound", func() bool {
		out := p.orrery(t, "goal", "get", d.Session)
		if len(p.requests) > 0 {
			t.Fatalf("launched past limit: %s", out.stdout)
		}
		return strings.Contains(out.stdout, "limited") && strings.Contains(out.stdout, "first case passed") &&
			strings.Contains(out.stdout, `"tokens":100`)
	})
	p.assertGoalTurns(t, 1)
}

func TestGoalParentClosure(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	parent := p.conversation(t, "commission")
	wantExit(t, p.orrery(t, "goal", "set", parent.Session, "--duration", "2h", "parent"), 0)
	p.goalChild(t, parent)
	child := p.goalPeer(t)
	child.run(t, fields{"tool": "goal_control", "input": fields{"operationId": "self", "action": "cancel"}}, false)
	child.run(
		t,
		fields{
			"tool":  "goal_update",
			"input": fields{"operationId": "stale", "expectedRevision": 999, "progress": "too late"},
		},
		false,
	)
	wantExit(t, p.orrery(t, "goal", "cancel", parent.Session), 0)
	waittest.Until(t, nil, "delegated work retired", func() bool {
		return strings.Contains(p.orrery(t, "goal", "get", child.Session).stdout, "cancelled")
	})
	p.assertGoalTurns(t, 2)
}

func TestGoalUnguided(t *testing.T) {
	t.Parallel()
	p := newPeerProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	d := p.conversation(t, "ordinary")
	d.send(t, fields{"prose": "done"})
	wantExit(t, daemon.stop(t), 0)
	daemon = p.startOrreryd(t, true)
	out := p.orrery(t, "goal", "list")
	wantExit(t, out, 0)
	if strings.TrimSpace(out.stdout) != "[]" {
		t.Fatal(out.stdout)
	}
	p.assertGoalTurns(t, 1)
}

func TestGoalReopen(t *testing.T) {
	t.Parallel()
	p := newPeerProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	d := p.conversation(t, "test")
	wantExit(t, p.orrery(t, "goal", "set", d.Session, "first"), 0)
	wantExit(t, p.orrery(t, "goal", "cancel", d.Session), 0)
	wantExit(t, p.orrery(t, "goal", "set", d.Session, "second"), 0)
	wantExit(t, p.orrery(t, "session", "say", d.Session, "/goal set revised"), 0)
	out := p.orrery(t, "goal", "get", d.Session)
	for _, word := range []string{"first", "revised", "cancelled"} {
		if !strings.Contains(out.stdout, word) {
			t.Fatal(out.stdout)
		}
	}
}

func TestGoalBlockedHandoff(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	d := p.conversation(t, "commission")
	p.goalChild(t, d)
	child := p.goalPeer(t)
	child.run(
		t,
		fields{
			"tool":  "goal_update",
			"input": fields{"operationId": "blocked", "status": "blocked", "reason": "need input"},
		},
		true,
	)
	child.send(t, fields{"return": fields{"status": "blocked", "result": "need input"}})
	d.send(t, fields{"prose": "waiting"})
	receipt := p.goalPeer(t)
	if receipt.Session != d.Session || !strings.Contains(receipt.Prompt, "blocked") {
		t.Fatal(receipt.Prompt)
	}
	p.assertGoalTurns(t, 3)
}

func TestGoalDispatchRestart(t *testing.T) {
	t.Parallel()
	p := newPeerProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	d := p.conversation(t, "test")
	wantExit(t, p.orrery(t, "goal", "set", d.Session, "objective"), 0)
	d.send(t, fields{"prose": "next"})
	next := p.goalPeer(t)
	wantExit(t, daemon.stop(t), 0)
	daemon = p.startOrreryd(t, true)
	next.run(
		t,
		fields{"tool": "goal_update", "input": fields{"operationId": "response", "progress": "investigating"}},
		true,
	)
	next.send(t, fields{"prose": "continue"})
	after := p.goalPeer(t)
	if after.Session != d.Session || !strings.Contains(after.Prompt, "objective") {
		t.Fatal(after.Prompt)
	}
	p.assertGoalTurns(t, 3)
}

// A Director can serve multiple Designs. Delivery cannot cancel other work
// that the owner started in that conversation.
func TestGoalDirectorDelivered(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	p.accept(t)
	d := p.ship(t)
	p.goalChild(t, d)
	child := p.goalPeer(t)
	p.fulfill(t, d)
	out := p.orrery(t, "goal", "get", child.Session)
	wantExit(t, out, 0)
	if !strings.Contains(out.stdout, "active") {
		t.Fatalf("lost unrelated goal after delivery: %s", out.stdout)
	}
	p.assertGoalTurns(t, 7)
}

func TestGoalReserve(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	d := p.conversation(t, "commission")
	wantExit(t, p.orrery(t, "goal", "set", d.Session, "--token-budget", "100", "investigate"), 0)
	p.goalGrant(t, d, 60, true)
	p.goalPeer(t)
	p.goalGrant(t, d, 60, false)
	if out := p.orrery(t, "goal", "get", d.Session); !strings.Contains(out.stdout, `"allocated":60`) {
		t.Fatal(out)
	}
	p.assertGoalTurns(t, 2)
}

func TestGoalResumeRestart(t *testing.T) {
	t.Parallel()
	p := newPeerProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	d := p.conversation(t, "start")
	wantExit(t, p.orrery(t, "goal", "set", d.Session, "inspect"), 0)
	wantExit(t, p.orrery(t, "goal", "pause", d.Session), 0)
	d.send(t, fields{"prose": "paused"})
	p.waitForEvent(t, d.Session, store.EventEngineTurnEnded, "")
	wantExit(t, p.orrery(t, "session", "interrupt", d.Session), 0)
	wantExit(t, p.orrery(t, "goal", "resume", d.Session), 0)
	next := p.goalPeer(t)
	wantExit(t, daemon.stop(t), 0)
	daemon = p.startOrreryd(t, true)
	next.run(t, fields{"tool": "goal_update", "input": fields{"operationId": "next", "progress": "first test"}}, true)
	next.send(t, fields{"prose": "continue"})
	if after := p.goalPeer(t); after.Session != d.Session {
		t.Fatal(after.Session)
	}
	p.assertGoalTurns(t, 3)
}

func TestGoalIndependentEnds(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	d := p.conversation(t, "test")
	wantExit(t, p.orrery(t, "goal", "set", d.Session, "--duration", "2h", "investigate"), 0)
	p.goalChild(t, d)
	first := p.goalPeer(t)
	p.goalChild(t, d)
	other := p.goalPeer(t)
	d.run(
		t,
		fields{
			"tool":  "goal_update",
			"input": fields{"operationId": "wait", "status": "waiting", "dependency": first.Session},
		},
		true,
	)
	p.yieldWake(t, d, "waiting")
	var g struct{ ID, Status, Dependency string }
	for _, child := range []*deliveryPeer{other, first} {
		child.run(
			t,
			fields{
				"tool":  "goal_update",
				"input": fields{"operationId": "done", "status": "complete", "evidence": "passed"},
			},
			true,
		)
		child.send(t, fields{"return": fields{"status": "done", "result": "ok"}})
		if child == other {
			next := p.wakeEvent(t, d.Session, "step_end", other.Session)
			view := next.run(t, fields{"tool": "goal_get", "input": fields{}}, true)
			if err := json.Unmarshal([]byte(view), &g); err != nil {
				t.Fatal(err)
			}
			if g.ID == "" || g.Status != "waiting" || g.Dependency != first.Session {
				t.Fatalf("want Goal waiting on %s, got %s", first.Session, view)
			}
			p.yieldWake(t, next, "independent work")
			p.assertGoalTurns(t, 4)
		}
	}
	receipt := p.startedConversation(t, d.Session)
	var request struct {
		Message struct{ Content []struct{ Text string } }
	}
	if err := json.Unmarshal([]byte(receipt.Prompt), &request); err != nil || len(request.Message.Content) != 1 {
		t.Fatalf("unexpected provider message %s: %v", receipt.Prompt, err)
	}
	body := request.Message.Content[0].Text
	// Match whole IDs (including the Goal's revision suffix) and the reported outcome.
	words := regexp.MustCompile(`[\w-]+`).FindAllString(body, -1)
	if !slices.Contains(words, g.ID) || !slices.Contains(words, first.Session) || !slices.Contains(words, "done") ||
		strings.Contains(receipt.Prompt, other.Session) {
		t.Fatalf("want Goal %s continued for step %s alone, got %s", g.ID, first.Session, body)
	}
	p.assertGoalTurns(t, 5)
}

func TestGoalStepLimit(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	d := p.conversation(t, "commission")
	p.goalGrant(t, d, 100, true)
	child := p.goalPeer(t)
	child.send(
		t,
		fields{
			"return": fields{"status": "partial", "result": "next test"},
			"usage":  fields{"input_tokens": 80, "output_tokens": 20},
		},
	)
	waittest.Until(t, nil, "step stopped at token limit", func() bool {
		out := d.run(t, fields{"tool": "step_status", "input": fields{"id": child.Session}}, true)
		if strings.Contains(out, `"end":"done"`) {
			t.Fatal(out)
		}
		return strings.Contains(out, `"end":"stopped"`) || strings.Contains(out, `"status":"partial"`)
	})
	out := d.run(t, fields{"tool": "step_result", "input": fields{"id": child.Session, "field": "result"}}, true)
	if !strings.Contains(out, "next test") {
		t.Fatal(out)
	}
}

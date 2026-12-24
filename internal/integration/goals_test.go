package integration_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/waittest"
)

func TestGoalConversation(t *testing.T) {
	p := newDeliveryProject(t)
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
	p := newDeliveryProject(t)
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
	p := newDeliveryProject(t)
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
				"goal":      fields{"objective": "investigate", "duration": "1h"},
			},
		},
		true,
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
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	d := p.conversation(t, "test")
	wantExit(t, p.orrery(t, "goal", "set", d.Session, "objective"), 0)
	for range 2 {
		d.send(t, fields{"prose": ""})
		d = p.goalPeer(t)
	}
	d.send(t, fields{"prose": ""})
	waittest.Until(t, nil, "goal stops on repeated empty turns", func() bool {
		out := p.orrery(t, "goal", "get", d.Session)
		return strings.Contains(out.stdout, "blocked")
	})
	p.assertGoalTurns(t, 3)
}

func TestGoalLimit(t *testing.T) {
	p := newDeliveryProject(t)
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
	p := newDeliveryProject(t)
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

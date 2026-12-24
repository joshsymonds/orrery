package integration_test

import (
	"encoding/json"
	"github.com/joshsymonds/orrery/internal/waittest"
	"strings"
	"testing"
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
	d.run(t, fields{"tool": "goal_control", "input": fields{"operationId": "expand", "action": "extend", "duration": "4h"}}, false)
	d.run(t, fields{"tool": "goal_get", "input": fields{"session": "other"}}, false)
	for i := range 11 {
		d.run(t, fields{"tool": "goal_update", "input": fields{"operationId": string(rune('a' + i)), "progress": strings.Repeat("x", i+1)}}, true)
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
	d.run(t, fields{"tool": "goal_update", "input": fields{"operationId": "done", "status": "complete", "evidence": "12 cases passed"}}, true)
	d.send(t, fields{"prose": "finished"})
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
	d.run(t, fields{"tool": "step_start", "input": fields{"agent": "example-peer", "schema": fields{"type": "object", "properties": fields{"status": fields{"type": "string"}, "result": fields{"type": "string"}}, "required": []string{"status", "result"}}, "workspace": p.repo, "prompt": "check", "purpose": "parser", "readOnly": true, "goal": fields{"objective": "investigate", "duration": "1h"}}}, true)
	child := p.goalPeer(t)
	child.send(t, fields{"prose": "done"})
	next := p.goalPeer(t)
	if next.Session != child.Session || !strings.Contains(next.Prompt, "investigate") {
		t.Fatal(next.Prompt)
	}
	next.run(t, fields{"tool": "goal_update", "input": fields{"operationId": "finish", "status": "complete", "evidence": "passed"}}, true)
	next.send(t, fields{"return": fields{"status": "done", "result": "checked"}})
}

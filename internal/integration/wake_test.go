package integration_test

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

func (p *deliveryProject) wakeStep(t *testing.T, caller *deliveryPeer) *deliveryPeer {
	t.Helper()
	raw := caller.run(t, fields{"mcp": "step_start", "input": fields{
		"agent": "example-peer", "workspace": p.repo, "readOnly": true,
		"prompt": "check the parser", "purpose": "parser",
		"schema": fields{
			"type":       "object",
			"properties": fields{"status": fields{"type": "string"}, "result": fields{"type": "string"}},
			"required":   []string{"status", "result"},
		},
	}}, true)
	var step struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(raw), &step); err != nil || step.ID == "" {
		t.Fatalf("step_start returned %s: %v", raw, err)
	}
	return p.startedConversation(t, step.ID)
}

// Subscribe before checking the stored result so even a fast peer cannot
// finish between the check and the start of the change stream.
func (p *deliveryProject) waitWakeChange(t *testing.T, what string, ready func() bool) {
	t.Helper()
	changes, cancel := p.openChanges(t)
	defer cancel()
	guard, stop := waittest.Guard(t)
	defer stop()
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-guard:
			cancel()
		case <-done:
		}
	}()
	for !ready() {
		stopIfFailed(t)
		if !changes.Receive() {
			t.Fatalf("waiting for %s: change stream ended: %v", what, changes.Err())
		}
	}
}

func (p *deliveryProject) yieldWake(t *testing.T, d *deliveryPeer, reply string) {
	t.Helper()
	before := len(p.historyOf(t, d.Session).Events)
	d.send(t, fields{"prose": reply})
	what := fmt.Sprintf("session %s to finish %q", d.Session, reply)
	p.waitWakeChange(t, what, func() bool {
		h := p.historyOf(t, d.Session)
		done, err := wakeTurnEnded(h.Events[before:])
		if err != nil || h.State == "failed" {
			t.Fatalf("waiting for %s: state %s (%s): %v", what, h.State, h.Reason, err)
		}
		return done
	})
}

// The first new end is definitive, even if another turn has already started.
func wakeTurnEnded(events []store.EngineEvent) (bool, error) {
	for _, event := range events {
		if event.Kind != store.EventEngineTurnEnded {
			continue
		}
		var end struct{ TerminalReason string }
		if err := json.Unmarshal([]byte(event.Payload), &end); err != nil || end.TerminalReason != "completed" {
			return false, fmt.Errorf("want completed turn, got %s", event.Payload)
		}
		return true, nil
	}
	return false, nil
}

func TestWakeTurnMissingReason(t *testing.T) {
	t.Parallel()
	end := store.EngineEvent{Kind: store.EventEngineTurnEnded, Payload: `{"subtype":"success","result":"Checking"}`}
	if done, err := wakeTurnEnded([]store.EngineEvent{end}); err == nil {
		t.Fatalf("turn ended without a terminal reason, want failure, got done=%t", done)
	}
}

func (p *deliveryProject) wakeEvent(t *testing.T, id, kind string, refs ...string) *deliveryPeer {
	t.Helper()
	t.Logf("waiting for %s in session %s with %q", kind, id, refs)
	d := p.startedConversation(t, id)
	d.wakeEventText(t, kind, refs...)
	return d
}

// Check the actual provider message, including the event boundary. A reference
// in a separate individual completion must not satisfy an aggregate wait.
func (d *deliveryPeer) wakeEventText(t *testing.T, kind string, refs ...string) string {
	t.Helper()
	var request struct {
		Message struct{ Content []struct{ Text string } }
	}
	if err := json.Unmarshal([]byte(d.Prompt), &request); err != nil || len(request.Message.Content) != 1 {
		t.Fatalf("unexpected provider message %s: %v", d.Prompt, err)
	}
	body := request.Message.Content[0].Text
	_, rest, opened := strings.Cut(body, `<orrery-event kind="`+kind+`"`)
	event, _, closed := strings.Cut(rest, "</orrery-event>")
	if !opened || !closed || strings.Count(body, "<orrery-event ") != 1 {
		t.Fatalf("want one %s event, got %s", kind, body)
	}
	for _, ref := range refs {
		if !strings.Contains(event, ref) {
			t.Fatalf("missing %q in %s", ref, body)
		}
	}
	return event
}

func TestWakeOrdinaryStepAndInterfaces(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	d := p.conversation(t, "Delegate a parser check")
	child := p.wakeStep(t, d)
	p.yieldWake(t, d, "Checking the parser")
	child.send(t, fields{"return": fields{"status": "done", "result": "parsed twelve cases"}})
	next := p.wakeEvent(t, d.Session, "step_end", `id="step:`+child.Session+`"`, `end="done"`, "parsed twelve cases")
	p.yieldWake(t, next, "Parser checked")
	const ordinaryTurns = 3
	p.assertGoalTurns(t, ordinaryTurns)

	// Reuse the checkout and daemon, but register wakes only in a fresh conversation.
	p.checkWakeInterfaces(t, ordinaryTurns)
}

func TestWakeOrdinaryCommand(t *testing.T) {
	t.Parallel()
	p := newPeerProject(t)
	hold, held := p.gateway(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()

	for _, tc := range []struct {
		op    string
		phase string
		exit  int32
		turns int
	}{
		{"check-parser", "passed", 0, 2},
		{"check-build", "failed", 7, 4},
	} {
		t.Logf("running %s, expecting %s", tc.op, tc.phase)
		d := p.conversation(t, "Run checks")
		if tc.exit == 0 {
			syncResult := d.runMCPCommand(t, fields{
				"operationId": "inline", "argv": []string{"echo", "inline result"}, "await": true,
			})
			if syncResult.Phase != "passed" || syncResult.Output != "inline result\n" {
				t.Fatal(syncResult)
			}
		}
		op := tc.op
		cmd := p.launching(op, hold+"; echo checked; exit "+strconv.Itoa(int(tc.exit)))
		start := d.runMCPCommand(t, fields{"operationId": op, "argv": cmd})
		if start.OperationId != op || start.Execution == "" || start.ExitCode != nil {
			t.Fatal(start)
		}
		gate := takeHeld(t, held)
		if tc.exit == 0 {
			p.yieldWake(t, d, "Checking")
			gate.Close()
		} else {
			// A later await must not erase the original async obligation.
			gate.Close()
			end := d.runMCPCommand(t, fields{"operationId": op, "await": true})
			if end.Phase != tc.phase || end.GetExitCode() != tc.exit {
				t.Fatal(end)
			}
			p.yieldWake(t, d, "Read check log")
		}
		next := p.wakeEvent(t, d.Session, "command_end", op, tc.phase)
		got := next.runMCPCommand(t, fields{"operationId": op})
		if got.Execution != start.Execution || got.ExitCode == nil || got.GetExitCode() != tc.exit ||
			got.Phase != tc.phase || got.Output != "checked\n" || p.launchesOf(t, op) != 1 {
			t.Fatal(got)
		}
		p.yieldWake(t, next, "Check finished")
		p.assertGoalTurns(t, tc.turns)
	}
}

func checkWake(t *testing.T, d *deliveryPeer, surface, name string, input fields, want string) {
	t.Helper()
	raw := d.run(t, fields{surface: name, "input": input}, true)
	checkWakeResult(t, surface, name, input, want, raw)
}

func checkWakeResult(t *testing.T, surface, name string, input fields, want, raw string) {
	t.Helper()
	var got struct {
		ID     string `json:"id"`
		Status string `json:"status"`
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil || got.ID != input["id"] || got.Status != want ||
		(want == "fired" && got.Reason == "") {
		t.Fatalf("%s %s: expected %v %s, got %s (%v)", surface, name, input["id"], want, raw, err)
	}
}

func (p *deliveryProject) checkWakeInterfaces(t *testing.T, priorTurns int) {
	t.Helper()
	hold, held := p.gateway(t)
	d := p.conversation(t, "Check the parser and build together")
	child := p.wakeStep(t, d)
	const build = "build-tool"
	d.runMCPCommand(t, fields{"operationId": build, "argv": p.launching(build, hold+"; echo built")})
	gate := takeHeld(t, held)
	const id = "parser-and-build"
	key := fields{"id": id}
	wait := fields{"id": id, "steps": []string{child.Session}, "commands": []string{build}, "mode": "all"}
	checkWake(t, d, "tool", "wake_when", wait, "pending")
	checkWake(t, d, "mcp", "wake_when", wait, "pending")
	checkWake(t, d, "mcp", "wake_inspect", key, "pending")

	// Cancel a different registration from the other interface. Its child
	// must still finish and wake the caller while the build is held.
	other := p.wakeStep(t, d)
	cancel := fields{"id": "separate"}
	checkWake(t, d, "mcp", "wake_when", fields{"id": "separate", "steps": []string{other.Session}}, "pending")
	checkWake(t, d, "tool", "wake_cancel", cancel, "cancelled")
	checkWake(t, d, "mcp", "wake_cancel", cancel, "cancelled")
	p.yieldWake(t, d, "Checks running")
	child.send(t, fields{"return": fields{"status": "done", "result": "parser passed"}})
	rig := stepReadoptRig{f: p.engineFixture}
	p.waitWakeChange(t, "step "+child.Session+" to finish", func() bool {
		step := rig.step(t, child.Session)
		if step.End != "" && step.End != "done" {
			t.Fatal(step)
		}
		return step.End == "done"
	})
	other.send(t, fields{"return": fields{"status": "done", "result": "independent"}})
	sibling := p.wakeEvent(t, d.Session, "step_end", `id="step:`+other.Session+`"`, "independent")
	checkWake(t, sibling, "tool", "wake_inspect", key, "pending")
	checkWake(t, sibling, "mcp", "wake_inspect", cancel, "cancelled")
	p.yieldWake(t, sibling, "Still building")
	p.assertGoalTurns(t, priorTurns+4)
	gate.Close()
	next := p.wakeEvent(t, d.Session, "wake", `id="wake:`, id, child.Session, build)
	checkWake(t, next, "mcp", "wake_inspect", key, "fired")
	checkWake(t, next, "tool", "wake_when", wait, "fired")
	if got := next.runMCPCommand(t, fields{"operationId": build}); got.Phase != "passed" || got.Output != "built\n" {
		t.Fatal(got)
	}
	raw := next.run(t, fields{"mcp": "step_result", "input": fields{"id": child.Session, "field": "result"}}, true)
	if raw != "parser passed" {
		t.Fatal(raw)
	}
	p.yieldWake(t, next, "Both checked")
	p.assertGoalTurns(t, priorTurns+5)
}

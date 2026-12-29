package enginehost

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/store"
)

type goalProcess struct {
	*cronCodexProcess
	prefix string
}

func (p *goalProcess) Stdout() io.ReadCloser {
	return struct {
		io.Reader
		io.Closer
	}{io.MultiReader(strings.NewReader(p.prefix), p.pr), p.pr}
}

func readoptGoal(t *testing.T, live *liveSession, harness, prefix string, owed int, written ...string) *goalProcess {
	t.Helper()
	p := &goalProcess{&cronCodexProcess{cursorProcess: newCursorProcess(nil)}, prefix}
	row := store.EngineRow{ID: live.id, Harness: harness, NativeThread: "thread"}
	opts := session.ReadoptOptions{From: 1, Consumed: 1 + int64(len(prefix)), Written: written, Owed: owed}
	s, lines, err := savedSelection(row).readopt(t.Context(), p, row, opts, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Stop() })
	live.sess = s
	if prefix != "" {
		want := session.Lifecycle{CommandUUID: "goal", State: session.LifecycleStarted}
		if len(lines) != 1 || len(lines[0].Events) != 1 || lines[0].Events[0] != want {
			t.Fatalf("replay %+v", lines)
		}
	}
	return p
}

func (p *goalProcess) feed(t *testing.T, live *liveSession, raw string) session.Line {
	t.Helper()
	if _, err := io.WriteString(p.pw, raw+"\n"); err != nil {
		t.Fatal(err)
	}
	line, ok := <-live.sess.Lines()
	if !ok {
		t.Fatal("driver closed")
	}
	return line
}

// The controller committed the Goal start before detaching. The holder keeps
// running. On reattachment the driver can see the end and the next start
// before the manager has recorded either one.
func TestGoalInterruptAfterReadopt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		harness, start, end, next string
	}{
		{
			roles.HarnessClaude,
			`{"type":"command_lifecycle","command_uuid":"goal","state":"started"}`,
			`{"type":"result","subtype":"success","result":"done","user_message_uuids":["goal"]}`,
			`{"type":"command_lifecycle","command_uuid":"ordinary","state":"started"}`,
		},
		{
			roles.HarnessMuse,
			`{"lifecycle":{"commandUuid":"goal","state":"started"}}`,
			`{"end":{"answered":["goal"],"subtype":"completed"}}`,
			`{"lifecycle":{"commandUuid":"ordinary","state":"started"}}`,
		},
		{
			roles.HarnessCodex,
			`{"id":"start:goal","result":{"turn":{"id":"t1"}}}`,
			`{"method":"turn/completed","params":{"turn":{"id":"t1","status":"completed"}}}`,
			`{"id":"start:ordinary","result":{"turn":{"id":"t2"}}}`,
		},
	} {
		t.Run(tc.harness, func(t *testing.T) {
			t.Parallel()
			c, g, _ := limitFixture(t)
			limitOps(t, c, limitPrompt(g), limitStart("goal"),
				store.EnginePrompt{ID: limitSession, WriteID: "ordinary", Sender: store.PromptSenderOwner})
			live := c.Manager.sessions[limitSession]
			p := readoptGoal(t, live, tc.harness, tc.start+"\n", 2, "goal", "ordinary")
			for _, raw := range []string{tc.end, tc.next} {
				line := p.feed(t, live, raw)
				if len(line.Events) == 0 {
					t.Fatalf("no events for %s", raw)
				}
			}
			if live.sess.UnansweredPrompts() != 1 {
				t.Fatal("expected only ordinary work to remain")
			}
			if err := c.interruptGoal(t.Context(), g); err != nil {
				t.Fatal(err)
			}
			if live.interrupting || p.writes.Len() != 0 {
				t.Fatalf("stale Goal interrupted next turn: marked=%t writes=%s", live.interrupting, p.writes.String())
			}
		})
	}
}

// An owner Say has been recorded but not transmitted. The Goal finishes
// at the driver while its end is still waiting for the manager's order lock.
// A plain interrupt here would arm Codex to interrupt the next turn/start.
func TestGoalInterruptBetweenCodexTurns(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, g, _ := limitFixture(t)
	live := c.Manager.sessions[limitSession]
	delete(c.Manager.sessions, limitSession)
	limitOps(t, c, store.EngineLaunch{ID: limitSession}, limitPrompt(g),
		store.EnginePromptState{ID: limitSession, WriteID: "goal", State: store.PromptQueued})
	due, err := c.reconcile(ctx, limitSession, g.Until)
	if err != nil || due.IsZero() {
		t.Fatalf("waiting for attachment: due=%v err=%v", due, err)
	}
	p := readoptGoal(t, live, roles.HarnessCodex, "", 0)
	c.Manager.sessions[limitSession] = live
	if err = c.Manager.sendUnwritten(ctx, live, []store.HolderPrompt{{WriteID: "goal", Text: "verify"}}); err != nil {
		t.Fatal(err)
	}
	start := p.feed(t, live, `{"id":"start:goal","result":{"turn":{"id":"t1"}}}`)
	want := session.Lifecycle{CommandUUID: "goal", State: session.LifecycleStarted}
	if len(start.Events) != 1 || start.Events[0] != want {
		t.Fatalf("start %+v", start)
	}
	limitOps(t, c, limitStart("goal"))
	live.sess.ExpectPrompt("ordinary")
	limitOps(t, c, store.EnginePrompt{ID: limitSession, WriteID: "ordinary", Sender: store.PromptSenderOwner})
	p.feed(t, live, `{"method":"turn/completed","params":{"turn":{"id":"t1","status":"completed"}}}`)
	if live.sess.UnansweredPrompts() != 1 {
		t.Fatal("expected only ordinary work to remain")
	}
	if due, err = c.reconcile(ctx, limitSession, due); err != nil || due.IsZero() {
		t.Errorf("waiting for recorded end: due=%v err=%v", due, err)
	}
	if err = c.Manager.transmit(live, "new question", "ordinary"); err != nil {
		t.Fatal(err)
	}
	p.feed(t, live, `{"method":"turn/started","params":{"turn":{"id":"t2"}}}`)
	limitOps(t, c, store.EngineTurnEnded{ID: limitSession, Answered: []string{"goal"}}, limitStart("ordinary"))
	if due, err = c.reconcile(ctx, limitSession, due); err != nil || !due.IsZero() {
		t.Errorf("settle: due=%v err=%v", due, err)
	}
	writes := p.writes.String()
	if live.interrupting || strings.Contains(writes, "turn/interrupt") || strings.Count(writes, "turn/start") != 2 {
		t.Fatalf("marked=%t writes=%s", live.interrupting, p.writes.String())
	}
}

const legacyGoalStart = `{"lifecycle":{"commandUuid":"goal","state":"started"}}` + "\n"

func legacyBridgeFixture(t *testing.T) (*Goals, time.Time, *liveSession, *goalProcess) {
	t.Helper()
	c, g, _ := limitFixture(t)
	m := c.Manager
	m.writer = NewWriter(WriterConfig{Applier: c.DB, Now: fixedClock})
	startRun(t, m.writer)
	limitOps(t, c, store.EngineLaunch{ID: limitSession}, limitPrompt(g), limitStart("goal"))
	live := m.sessions[limitSession]
	p := readoptGoal(t, live, roles.HarnessMuse, legacyGoalStart, 1, "goal")
	return c, g.Until, live, p
}

// A pre-upgrade bridge ignores message_uuid. A new Say must survive another
// controller restart without shielding the current Goal or taking its stop.
func TestGoalInterruptLegacyBridge(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, expiry, live, p := legacyBridgeFixture(t)
	m := c.Manager
	if err := m.Say(ctx, SayRequest{ID: live.id, PromptID: "ask", Text: "ordinary question"}); err != nil {
		t.Fatal(err)
	}
	if p.writes.Len() != 0 {
		t.Errorf("successor already at legacy bridge: %s", p.writes.String())
	}
	re := &readoption{row: store.EngineRow{ID: live.id}, written: []string{"goal"}}
	if n, err := m.owedPrompts(ctx, live.id, nil); err != nil || n != 0 {
		t.Fatalf("holder without applied writes owes %d answers: %v", n, err)
	}
	owed, err := m.owedPrompts(ctx, live.id, re.written)
	if err != nil || owed != 1 {
		t.Fatalf("holder owes %d answers, want only the Goal: %v", owed, err)
	}
	pending, err := m.sealPrompts(ctx, re)
	if err != nil || len(pending) != 1 || pending[0].Text != "ordinary question" {
		t.Fatalf("unwritten prompts %+v, %v", pending, err)
	}
	live = &liveSession{id: live.id, turning: true}
	m.sessions[live.id] = live
	p = readoptGoal(t, live, roles.HarnessMuse, legacyGoalStart, owed, re.written...)
	if err = m.sendPending(ctx, live, pending, re, nil); err != nil {
		t.Fatal(err)
	}
	if due, err := c.reconcile(ctx, live.id, expiry); err != nil || !due.IsZero() {
		t.Errorf("expiry still pending: %v, %v", due, err)
	}
	if got := p.writes.String(); !strings.Contains(got, `"message_uuid":"goal"`) || strings.Count(got, "\n") != 1 {
		t.Fatalf("expected only the Goal interrupt: %s", got)
	}
	end := p.feed(t, live, `{"end":{"answered":["goal"],"subtype":"interrupted"}}`)
	m.recordLine(ctx, live, newRecorder(live.id), end, "")
	if got := p.writes.String(); strings.Count(got, "ordinary question") != 1 ||
		!strings.Contains(got, pending[0].WriteID) {
		t.Fatalf("missing or duplicated successor: %s", got)
	}
}

// The reader already has the end when the owner takes back both queued
// prompts. Neither should keep the session working or reappear on replay.
func TestGoalInterruptLegacyBridgeCancel(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, _, live, p := legacyBridgeFixture(t)
	m := c.Manager
	for _, id := range []string{"withdraw", "interrupt"} {
		if err := m.Say(ctx, SayRequest{ID: live.id, PromptID: id, Text: id}); err != nil {
			t.Fatal(err)
		}
	}
	end := p.feed(t, live, `{"end":{"answered":["goal"],"subtype":"completed"}}`)
	if p.writes.Len() != 0 {
		t.Fatalf("prompts already sent: %s", p.writes.String())
	}
	// A mistaken provider cancellation would wait for a reply from the stalled peer.
	withdraw, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	texts, err := m.Withdraw(withdraw, live.id, "withdraw")
	if err != nil || len(texts) != 1 || texts[0] != "withdraw" {
		t.Fatalf("withdrawal %v, %v", texts, err)
	}
	ids, err := m.recordOwnerInterrupt(ctx, live)
	if err != nil {
		t.Fatal(err)
	}
	texts, err = m.ownerTexts(ctx, live.id, ids)
	if err != nil || len(texts) != 1 || texts[0] != "interrupt" {
		t.Fatalf("interrupt %v, %v", texts, err)
	}
	m.recordLine(ctx, live, newRecorder(live.id), end, "")
	pending, err := m.sealPrompts(ctx, &readoption{row: store.EngineRow{ID: live.id}, written: []string{"goal"}})
	if err != nil || len(pending) != 0 || live.turning || p.writes.Len() != 0 {
		t.Fatalf("pending %+v, turning %t, writes %s, err %v", pending, live.turning, p.writes.String(), err)
	}
}

type sayAfterCount struct {
	Store
	say func() error
}

func (s sayAfterCount) HolderPromptsUnanswered(ctx context.Context, id string, written []string) (int, error) {
	n, err := s.Store.HolderPromptsUnanswered(ctx, id, written)
	if err != nil {
		return 0, err
	}
	return n, s.say()
}

// A held attachment accepts a Say just after counting the Goal. Another
// Say arrives once live. Neither can precede the stop on legacy stdin.
func TestGoalInterruptLegacyBridgeHeldSay(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, g := attachGoal(t)
	m := c.Manager
	limitOps(t, c, store.EngineLaunch{ID: limitSession}, limitPrompt(g), limitStart("goal"))
	ado := &adoption{id: g.Session, left: make(chan struct{})}
	m.attachWaits[g.Session] = ado
	re := &readoption{row: store.EngineRow{ID: g.Session}, written: []string{"goal"}, ado: ado}
	m.store = sayAfterCount{m.store, func() error {
		return m.Say(ctx, SayRequest{ID: g.Session, Text: "during attach"})
	}}
	owed, err := m.owedPrompts(ctx, g.Session, re.written)
	if err != nil {
		t.Fatal(err)
	}
	live := &liveSession{id: g.Session, turning: true}
	p := readoptGoal(t, live, roles.HarnessMuse, legacyGoalStart, owed, re.written...)
	pending, err := m.sealPrompts(ctx, re)
	if err != nil || len(pending) != 1 || pending[0].Text != "during attach" {
		t.Fatalf("held prompts %+v, %v", pending, err)
	}
	if err = m.sendPending(ctx, live, pending, re, nil); err != nil {
		t.Fatal(err)
	}
	m.sessions[live.id] = live
	m.leaveAttachWait(ado)
	if err = m.Say(ctx, SayRequest{ID: live.id, Text: "after attach"}); err != nil {
		t.Fatal(err)
	}
	if due, err := c.reconcile(ctx, live.id, g.Until); err != nil || !due.IsZero() {
		t.Fatalf("expiry still pending: %v, %v", due, err)
	}
	if got := p.writes.String(); strings.Count(got, "\n") != 1 || !strings.Contains(got, `"message_uuid":"goal"`) {
		t.Fatalf("holder owed %d, expected only the Goal interrupt: %s", owed, got)
	}
	end := p.feed(t, live, `{"end":{"answered":["goal"],"subtype":"interrupted"}}`)
	m.recordLine(ctx, live, newRecorder(live.id), end, "")
	if got := p.writes.String(); strings.Count(got, "during attach") != 1 || strings.Contains(got, "after attach") {
		t.Fatalf("expected only the held Say to advance: %s", got)
	}
	end = p.feed(t, live, `{"end":{"answered":["`+pending[0].WriteID+`"],"subtype":"completed"}}`)
	m.recordLine(ctx, live, newRecorder(live.id), end, "")
	if got := p.writes.String(); strings.Count(got, "after attach") != 1 || strings.Count(got, "\n") != 3 {
		t.Fatalf("expected the second Say once after the first ended: %s", got)
	}
}

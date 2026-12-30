package integration_test

import (
	"os"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/waittest"
)

func endedCapture(s *v1.Design, id string) *v1.CommandAttempt {
	for _, a := range s.Attempts {
		if a.Id == id && a.Ended != 0 {
			return a
		}
	}
	return nil
}

func TestDeliveryCaptureWait(t *testing.T) {
	p := newDeliveryProject(t)
	held := p.holdFirstCheck(t)
	daemon := p.startVadad(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	p.control(t, "enable", "environment", fields{"activate": "host", "share": true})
	request := fields{"argv": []string{"./check"}, "revision": p.base, "async": true, "share": true}
	first := e.act(t, "first", "capture", request).Attempt.Id
	guard, stop := waittest.Guard(t)
	defer stop()
	select {
	case conn := <-held:
		defer conn.Close()
		if joined := e.act(t, "comparison", "capture", request).Attempt.Id; joined != first {
			t.Fatal("comparison did not share the first capture", joined, first)
		}
		revision := e.commit(t, "sed -i 's/:-null/-/' list")
		wait := fields{"event": "capture:comparison", "detail": "Need the base result"}
		e.act(t, "yield", "wait", wait)
		e.act(t, "yield", "wait", wait)
		e.finish(t, "blocked", "Repair committed while the base comparison runs")
		before := p.returned(t, e.Session)
		if len(before.Invocations) != 1 || len(before.Waits) != 1 || before.Waits[0].Satisfied {
			t.Fatal("unexpected work before completion", before.Invocations, before.Waits)
		}
		p.control(t, "pause", "execution", "EXECUTION_INTENT_PAUSED")
		killVadad(t, daemon)
		conn.Close()
		daemon = p.startVadad(t, true)
		s := p.until(t, func(s *v1.Design) bool { return endedCapture(s, first) != nil })
		if !s.Waits[0].Satisfied || len(s.Invocations) != 2 || s.Invocations[1].State != "queued" {
			t.Fatal("completion must queue one wake with the receipt", s.Waits, s.Invocations)
		}
		p.control(t, "resume", "execution", "EXECUTION_INTENT_ACTIVE")
		next := p.next(t, "Engineer", "capture:comparison")
		head := next.run(t, fields{"argv": []string{"git", "rev-parse", "HEAD"}}, true)
		if !strings.Contains(next.Prompt, "Attempt first failed") || head != revision {
			t.Fatal("wake lost result or retained work", next.Prompt)
		}
		raw := next.run(t, fields{
			"tool": "delivery_inspect", "input": fields{"designId": "list", "part": "attempt", "id": "comparison"},
		}, true)
		if !strings.Contains(raw, "failed") || !strings.Contains(raw, p.base) {
			t.Fatal(raw)
		}
		if data, err := os.ReadFile(p.root + "/checks"); err != nil || string(data) != "run\n" {
			t.Fatal("comparison ran more than once", string(data), err)
		}
	case <-guard:
		t.Fatal("comparison did not start")
	}
}

func TestDeliveryCaptureBeforeWait(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startVadad(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	probe := e.act(t, "probe", "capture", fields{"argv": []string{"echo", "probe-output"}, "async": true})
	s := p.until(t, func(s *v1.Design) bool { return endedCapture(s, probe.Attempt.Id) != nil })
	if len(s.Signals) != 0 || len(s.Notices) != 1 {
		t.Fatal("unsolicited completion", s.Signals, s.Notices)
	}
	wait := fields{"event": "capture:probe", "detail": "Need the result"}
	answer := e.act(t, "yield", "wait", wait).GetAnswer()
	if answer.GetEvent() != "capture:probe" || !strings.Contains(answer.Detail, "passed") ||
		strings.Contains(answer.Detail, "probe-output") {
		t.Fatal("expected a compact inline completion", answer)
	}
	e.finish(t, "blocked", "Probe settled. Need a Director decision.")
	p.next(t, "Director", "Engineer blocked")
}

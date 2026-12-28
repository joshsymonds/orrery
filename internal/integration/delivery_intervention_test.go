package integration_test

import (
	"os"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func (p *deliveryProject) returned(t *testing.T, id string) *v1.Design {
	t.Helper()
	if p.isDirector(id) {
		// A second notice can start the next turn before this read.
		p.waitForHistory(t, id, func(h store.EngineHistory) bool {
			completed := 0
			for _, event := range h.Events {
				if event.Kind == store.EventEngineTurnEnded {
					completed++
				}
			}
			return completed >= p.turns[id]
		})
		return p.inspect(t, 0).Design
	}
	return p.until(t, func(s *v1.Design) bool {
		for _, i := range s.Invocations {
			if i.Id == id {
				return i.State == "ended"
			}
		}
		return false
	})
}

func TestDeliveryJ8StopWithdrawn(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	e := p.direct(t, "")
	p.control(t, "withdraw", "execution", "EXECUTION_INTENT_WITHDRAWN")
	p.control(t, "stop", "stop", e.Session)
	s := p.returned(t, e.Session)
	if len(s.Invocations) != 1 || s.Delivered != nil {
		t.Fatal(s)
	}
	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ8PausedReport(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	e := p.direct(t, "")
	p.control(t, "pause", "execution", "EXECUTION_INTENT_PAUSED")
	e.act(t, "context", "note", "Context for the successor")
	e.act(t, "seen", "observe", fields{"text": "base prints null"})
	e.act(t, "impact", "finding", fields{"text": "not an array", "observations": []string{"seen"}})
	e.finish(t, "blocked", "Need advice")
	s := p.returned(t, e.Session)
	if len(s.Findings) != 1 || len(s.Notices) != 2 || len(s.Invocations) != 1 {
		t.Fatal(s)
	}
	p.control(t, "read", "acknowledge", s.Notices[1].Id)
	if !p.inspect(t, 0).Design.Notices[1].Acknowledged {
		t.Fatal("owner acknowledgment lost")
	}
	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ8Crossing(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	e := p.direct(t, "")
	e.act(
		t,
		"work",
		"delegate",
		fields{"id": "patch", "title": "Render", "brief": "Write example", "owned": []string{"example"}},
	)
	i := p.next(t, "Implementer", "assignment")
	p.control(t, "pause", "execution", "EXECUTION_INTENT_PAUSED")
	i.commit(t, "echo sample >example")
	i.finish(t, "done", "Example retained")
	p.returned(t, i.Session)
	e.finish(t, "blocked", "Waiting for patch")
	s := p.returned(t, e.Session)
	if len(s.Notices) != 2 || s.Notices[1].Recipient == e.Session {
		t.Fatal("notice stranded during pause")
	}
	p.control(t, "resume", "execution", "EXECUTION_INTENT_ACTIVE")
	next := p.next(t, "Engineer", "assignment returned")
	if !strings.Contains(next.Prompt, s.Notices[1].Id) {
		t.Fatal(next.Prompt)
	}
	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ9EarlyAnswer(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	e := p.direct(t, "")
	signal := fields{"event": "device-ready", "detail": "phone"}
	e.act(t, "device", "wait", signal)
	p.control(t, "sig", "signal", signal)
	e.notice(t, "device-ready")
	e.commit(t, `sed -i 's/:-null/-/' list`)
	e.act(t, "submit", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	e.finish(t, "ready", "Device arrived while I worked")
	s := p.returned(t, e.Session)
	if len(s.Invocations) != 2 || s.Changes[0].Engineer != e.Session {
		t.Fatal("answered wait launched a second Engineer")
	}
	p.next(t, "Reviewer", "candidate")
	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ9AskEngineer(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	e := p.direct(t, "")
	e.act(
		t,
		"work",
		"delegate",
		fields{"id": "patch", "title": "Render", "brief": "Write example", "owned": []string{"example"}},
	)
	i := p.next(t, "Implementer", "assignment")
	i.act(t, "question", "ask", fields{"event": "format", "detail": "JSON or text?"})
	s := p.inspect(t, 0).Design
	if len(s.Invocations) != 2 || len(s.Notices) != 2 || s.Notices[1].Recipient != e.Session {
		t.Fatal("question skipped the Engineer")
	}
	e.notice(t, "format", "JSON or text?")
	e.act(t, "answer", "answer", fields{"event": "format", "detail": "JSON"})
	i.notice(t, "format", "JSON")
	i.commit(t, "echo sample >example")
	i.finish(t, "done", "Example retained")
	s = p.returned(t, i.Session)
	if len(s.Invocations) != 2 || s.Assignments[0].Execution != i.Session || s.Assignments[0].Revision == "" {
		t.Fatal(s)
	}
	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ6LaterGrant(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	dest := p.target
	p.target = ""
	e := p.direct(t, "")
	p.target = dest
	e.commit(t, `sed -i 's/:-null/-/' list`)
	e.act(t, "submit", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	e.finish(t, "ready", "Ready for review")
	p.accept(t)
	s := p.until(t, func(s *v1.Design) bool {
		return len(s.Reviews) > 0 && s.Reviews[0].Conclusion != 0
	})
	if len(s.Notices) != 2 || len(s.Releases) != 0 {
		t.Error("missing owner notice or premature publication")
	}
	p.control(t, "allow", "grant", fields{"candidate": "fixed", "destinations": []string{dest}})
	sh := p.next(t, "Shipper", "accepted")
	sh.act(t, "install", "publish", dest)
	s = p.inspect(t, 0).Design
	if len(s.Invocations) != 3 || len(s.Reviews) != 1 || !s.Releases[0].Attempts[0].Confirmed {
		t.Fatal(s)
	}
	wantExit(t, daemon.stop(t), 0)
}

// Permission to install at a second destination does not require using it.
func TestDeliveryJ1UnusedPermission(t *testing.T) {
	p := newDeliveryProject(t)
	p.extra = p.target + "-spare"
	daemon := p.startOrreryd(t, true)
	e := p.direct(t, "")
	e.commit(t, `sed -i 's/:-null/-/' list`)
	e.act(
		t,
		"submit",
		"submit",
		fields{"id": "fixed", "changes": []string{"render"}, "destinations": []string{p.target}},
	)
	e.finish(t, "ready", "One installation")
	p.accept(t)
	director := p.ship(t)
	live := director.act(
		t,
		"installed",
		"capture",
		fields{"release": "fixed", "destination": p.target, "argv": []string{p.target}},
	)
	director.act(
		t,
		"delivered",
		"fulfill",
		fields{
			"releases":     []string{"fixed"},
			"observations": []string{live.Id},
			"explanation":  "The agreed installation renders the list.",
			"accounted": []fields{
				{
					"subject":     fields{"kind": "SUBJECT_KIND_RELEASE", "id": "fixed"},
					"explanation": "Second destination was optional.",
				},
			},
		},
	)
	director.finish(t, "done", "Delivered")
	if s := p.returned(t, director.Session); s.Delivered == nil || len(s.Releases[0].Attempts) != 1 {
		t.Fatal(s)
	}
	if _, err := os.Stat(p.extra); !os.IsNotExist(err) {
		t.Fatal("unexpected second installation", err)
	}
	wantExit(t, daemon.stop(t), 0)
}

package integration_test

import "testing"

// The peer can receive the prompt before the controller records the launch.
func TestDeliveryLaunchRestart(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	e := p.direct(t, "")
	wantExit(t, daemon.stop(t), 0)
	daemon = p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "submit", "submit", fields{"id": "fixed"})
	e.finish(t, "ready", "Fixed")
	s := p.returned(t, e.Session)
	if i := s.Invocations[1]; i.Fault != "" || i.Status != "ready" {
		t.Fatal("lost live Engineer on restart", i, s.History)
	}
	p.next(t, "Reviewer", "candidate")
}

package integration_test

import "testing"

func TestFieldProof(t *testing.T) {
	p := newDeliveryProject(t)
	secret := p.destination(t)
	start, addr := portableController(t, p, secret)
	daemon := start()
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	node := portableNode(t, p, addr, secret)
	defer func() { wantExit(t, node.stop(t), 0) }()
	const words = "Agree to keep the list empty."
	d := p.conversation(t, words)
	t.Log(d.Prompt)
	t.Log(submitDesigns(t, d, p.proposal("list", "AGREE", words)))
	t.Log(p.design(t, "list").DirectorSession)
}

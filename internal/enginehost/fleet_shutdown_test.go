package enginehost

import (
	"context"
	"testing"
)

// closeCountingTransport counts the Close calls its controller makes and otherwise has no transport behaviour.
type closeCountingTransport struct {
	FleetTransport
	closes int
}

func (c *closeCountingTransport) Close() { c.closes++ }

func TestCloseTransportEndsWatchersOnce(t *testing.T) {
	life, stopProof := context.WithCancel(context.Background())
	defer stopProof()
	transport := &closeCountingTransport{}
	recoveries := 0
	c := &RuledController{
		closeRecovery: func() { recoveries++ },
		Managed:       &FleetIngress{Transport: transport, proof: &proofBinding{stop: stopProof}},
	}
	c.CloseTransport()
	c.CloseTransport()
	if recoveries != 1 {
		t.Fatalf("recovery closed %d times, want 1", recoveries)
	}
	if transport.closes != 1 {
		t.Fatalf("transport closed %d times, want 1", transport.closes)
	}
	if life.Err() == nil {
		t.Fatal("proof binding still running after CloseTransport")
	}
}

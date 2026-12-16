package main

import (
	"log/slog"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
)

// shutdownCountingTransport counts the Close calls of an activated fleet's transport and otherwise has no behaviour.
type shutdownCountingTransport struct {
	enginehost.FleetTransport
	closes int
}

func (c *shutdownCountingTransport) Close() { c.closes++ }

// Shutdown of an activated fleet closes its transport's local observers, and a shutdown that runs again, as a failed
// start's does, closes them once.
func TestFleetShutdownClosesTransportOnce(t *testing.T) {
	transport := &shutdownCountingTransport{}
	h := newSessionHost(slog.New(slog.DiscardHandler))
	h.fixedController = &enginehost.RuledController{Managed: &enginehost.FleetIngress{Transport: transport}}
	h.shutdown()
	if transport.closes != 1 {
		t.Fatalf("shutdown closed the activated transport %d times, want 1", transport.closes)
	}
	h.shutdown()
	if transport.closes != 1 {
		t.Fatalf("second shutdown closed the activated transport %d times, want 1", transport.closes)
	}
}

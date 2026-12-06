package server_test

import (
	"io"
	"slices"
	"testing"

	"connectrpc.com/connect"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// TestControllerPanesThroughNodeEchoRecordsHost sends a text from orrery-android to the controller's pane and to
// another host's pane through serve's SendText. Each send is recorded through the PaneSends client with the text, the
// client of the request's header and the host the call names, and each record is made before the Work reaches the
// Hosts client.
func TestControllerPanesThroughNodeEchoRecordsHost(t *testing.T) {
	t.Parallel()
	log := &sendLog{}
	recorder := &fakePaneSends{mark: func() { log.add("record") }}
	fleet := hostsFleet(t, &sendHosts{log: log})
	panes := sendClientPanes(t, sendTextHandler(t, fleet, recorder, io.Discard))
	hosts := []string{routingController, routingHost}

	for _, host := range hosts {
		if _, err := panes.SendText(t.Context(), connect.NewRequest(&orreryv1.SendTextRequest{
			Pane: routingPane, Text: routedText, Host: host,
		})); err != nil {
			t.Fatalf("Panes.SendText of %s's pane: %v", host, err)
		}
	}

	got := recorder.recorded()
	if len(got) != len(hosts) {
		t.Fatalf("PaneSends saw %d records, want %d", len(got), len(hosts))
	}
	for i, host := range hosts {
		if got[i].GetHost() != host || got[i].GetPane() != routingPane || got[i].GetText() != routedText ||
			got[i].GetClient() != sendClient {
			t.Fatalf("record %d = host %q pane %q text %q client %q, want host %q pane %q text %q client %q",
				i, got[i].GetHost(), got[i].GetPane(), got[i].GetText(), got[i].GetClient(),
				host, routingPane, routedText, sendClient)
		}
	}
	want := []string{
		"record", "forward " + routingController + " " + routingPane,
		"record", "forward " + routingHost + " " + routingPane,
	}
	if !slices.Equal(log.all(), want) {
		t.Fatalf("calls = %q, want each record before its forward %q", log.all(), want)
	}
}

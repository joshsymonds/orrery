package main

import (
	"net/http"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// Synthetic values only. The alert, its summary and the webhook's other fields are invented.
const (
	alertsWiringName    = "synthetic-alert-a"
	alertsWiringSummary = "synthetic summary a"
	alertsWiringBody    = `{
  "version": "4",
  "status": "firing",
  "receiver": "synthetic-receiver",
  "groupLabels": {"alertname": "synthetic-alert-a"},
  "commonAnnotations": {"runbook": "https://synthetic.example/runbook"},
  "externalURL": "https://synthetic.example/alertmanager",
  "alerts": [
    {
      "status": "firing",
      "labels": {"alertname": "synthetic-alert-a", "severity": "synthetic-severity", "instance": "synthetic-instance"},
      "annotations": {"summary": "synthetic summary a", "description": "synthetic description a", "runbook": "https://synthetic.example/runbook"},
      "generatorURL": "https://synthetic.example/prometheus/graph",
      "fingerprint": "synthetic-fingerprint-a"
    }
  ]
}`
)

// TestAlertsPostReachesDeskAsOneNotice checks that a webhook with one firing alert POSTed to the --metrics-listen of a
// --sessions orreryd reaches the desk stream as one notice line carrying the alert name and summary and nothing else
// from the webhook, and that GET /metrics still answers on the same listener.
func TestAlertsPostReachesDeskAsOneNotice(t *testing.T) {
	t.Parallel()
	addr, socket, release := metricsWiringHeld(t, "")
	close(release)
	// The session socket binds once reconcile is released, after the metrics listener.
	waittest.Until(t, nil, "the session socket listens", func() bool { return sessionSocketUp(socket) })

	desk := deskWatch(t, socket)
	if !desk.Receive() {
		t.Fatalf("no desk hello line: %v", desk.Err())
	}
	if got := desk.Msg().GetLineKind(); got != fleetv1.DeskLineKind_DESK_LINE_KIND_HELLO {
		t.Fatalf("first desk line kind = %v, want hello", got)
	}

	client := &http.Client{}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost,
		"http://"+addr+"/alerts", strings.NewReader(alertsWiringBody))
	if err != nil {
		t.Fatalf("request /alerts: %v", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("POST /alerts: %v", err)
	}
	if err := resp.Body.Close(); err != nil {
		t.Errorf("close POST /alerts body: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /alerts status = %d, want %d", resp.StatusCode, http.StatusOK)
	}

	if !desk.Receive() {
		t.Fatalf("no desk notice line: %v", desk.Err())
	}
	want := &fleetv1.WatchDeskResponse{
		LineKind: fleetv1.DeskLineKind_DESK_LINE_KIND_NOTICE,
		Host:     desk.Msg().GetHost(),
		Title:    alertsWiringName,
		Body:     alertsWiringSummary,
	}
	if !proto.Equal(desk.Msg(), want) {
		t.Errorf("desk notice line = %v, want exactly %v", desk.Msg(), want)
	}

	families := metricsWiringFamilies(t, addr)
	if got := metricsWiringValue(t, families, metricsWiringStart, nil); got == 0 {
		t.Errorf("%s = 0 on the listener that took the alert, want the start time", metricsWiringStart)
	}
}

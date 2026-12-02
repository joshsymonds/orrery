package main

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// TestDrainingRelayServesOnlyHostsOwnCallsOnceDraining checks that the relay serves every call until it drains, and
// then only a host's own: its Fleet calls and its holder links. Any other call, as a host's CLI call that would start new
// work, is answered 503 without reaching the services.
func TestDrainingRelayServesOnlyHostsOwnCallsOnceDraining(t *testing.T) {
	t.Parallel()
	var draining atomic.Bool
	reached := 0
	relay := drainingRelay(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached++
		w.WriteHeader(http.StatusOK)
	}), &draining)
	fleet := "/" + fleetv1connect.FleetName + "/Take"
	link := protocol.LinkPath + "h12"
	steps := "/orrery.engine.v1.Steps/Start"
	call := func(path string) int {
		rec := httptest.NewRecorder()
		relay.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, nil))
		return rec.Code
	}
	for _, path := range []string{fleet, link, steps} {
		if code := call(path); code != http.StatusOK {
			t.Errorf("before draining, %s answered %d, want 200", path, code)
		}
	}
	draining.Store(true)
	for _, path := range []string{fleet, link} {
		if code := call(path); code != http.StatusOK {
			t.Errorf("while draining, the host's own call %s answered %d, want 200", path, code)
		}
	}
	if code := call(steps); code != http.StatusServiceUnavailable {
		t.Errorf("while draining, %s answered %d, want 503", steps, code)
	}
	if reached != 5 {
		t.Errorf("the services were reached %d times, want 5: the refused call must not reach them", reached)
	}
}

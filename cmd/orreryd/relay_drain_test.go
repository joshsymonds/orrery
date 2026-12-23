package main

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
)

// TestDrainingRelayServesOnlyHostsOwnCallsOnceDraining checks that the relay serves every call until it drains, and
// then only a host's own: its Fleet calls. Any other call, as a host's CLI call that would start new work, is answered 503
// without reaching the services.
func TestDrainingRelayServesOnlyHostsOwnCallsOnceDraining(t *testing.T) {
	t.Parallel()
	var draining atomic.Bool
	reached := 0
	relay := drainingRelay(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached++
		w.WriteHeader(http.StatusOK)
	}), &draining)
	fleet := "/" + fleetv1connect.FleetName + "/Take"
	start := "/" + enginev1connect.EngineName + "/Start"
	call := func(path string) int {
		rec := httptest.NewRecorder()
		relay.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, nil))
		return rec.Code
	}
	for _, path := range []string{fleet, start} {
		if code := call(path); code != http.StatusOK {
			t.Errorf("before draining, %s answered %d, want 200", path, code)
		}
	}
	draining.Store(true)
	if code := call(fleet); code != http.StatusOK {
		t.Errorf("while draining, the host's own call %s answered %d, want 200", fleet, code)
	}
	if code := call(start); code != http.StatusServiceUnavailable {
		t.Errorf("while draining, %s answered %d, want 503", start, code)
	}
	if reached != 3 {
		t.Errorf("the services were reached %d times, want 3: the refused call must not reach them", reached)
	}
}

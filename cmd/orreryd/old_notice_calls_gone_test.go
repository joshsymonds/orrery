package main

import (
	"context"
	"log/slog"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/alertinbox"
	"github.com/joshsymonds/orrery/internal/alertinbox/alertinboxtest"
	"github.com/joshsymonds/orrery/internal/clientinbox"
	"github.com/joshsymonds/orrery/internal/clientinbox/clientinboxtest"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// inappPackage is the in-app hub's package, which orreryd no longer builds.
const inappPackage = "github.com/joshsymonds/orrery/internal/inapp"

// TestOldNoticeCallsGoneInbox checks that a notice orreryd routes reaches a registered device's inbox, and that the
// build holds no in-app hub. It wires the alert inbox and the router as serve does, without the hub, registers a device
// of the owner through the sessions socket, and routes a pane notice. The device's Inbox.Take sends the alert the
// notice raised. Then go list names orreryd's dependencies, and none of them is the in-app hub.
func TestOldNoticeCallsGoneInbox(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := openPaneStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	sinks := newPaneSinks(paneClock)
	renderers := make(clientinbox.Renderers)
	clients := newClientInbox(st, clientinboxtest.NewClock(inboxStart()), renderers)
	inbox := alertinbox.New(alertinbox.Config{
		Host: inboxHost, Registry: clients.devices, Queue: clients.queue, Users: st, Store: st,
		Relay: alertinboxtest.NewRelay(), Now: sinks.Now, After: sinks.After, Logger: slog.New(slog.DiscardHandler),
	})
	renderAlert := func(ctx context.Context, item clientinbox.Item) (*orreryv1.InboxTakeResponse, error) {
		return inbox.Item(ctx, item.Kind, item.Item)
	}
	renderers[clientinbox.ItemAlert] = renderAlert
	renderers[clientinbox.ItemCleared] = renderAlert
	clients.handlers.SetList(inbox.List)
	clients.handlers.SetAckAlerts(inbox.AckAlerts)
	if err := inbox.Start(ctx); err != nil {
		t.Fatalf("start alert inbox: %v", err)
	}
	t.Cleanup(inbox.Close)

	hub := newRelay(routeConfig(serveRouteInputs{
		Host: inboxHost, Now: sinks.Now, After: sinks.After, StoreAfter: sinks.After, Desk: sinks, Log: sinks,
		Logger: slog.New(slog.DiscardHandler), Inbox: inbox,
	}, newViewTracker(sinks.Now)), &relay{})
	t.Cleanup(hub.router.Close)
	hub.router.Attach(ctx, st)

	devices, items := inboxClients(t, serveSessionsSock(t, clients.handlers))
	if _, err := devices.Register(ctx, registerRequest(inboxUser, inboxDeviceA)); err != nil {
		t.Fatalf("Register of %s for %s: %v", inboxDeviceA, inboxUser, err)
	}

	hub.router.Notify(ctx, viewNotice(inboxPaneKey()))
	hub.router.Wait()
	open := openAlertsOf(t, st)
	if len(open) != 1 {
		t.Fatalf("open alerts after the routed notice = %d, want one", len(open))
	}

	takeCtx, endTake := context.WithCancel(ctx)
	defer endTake()
	take, err := items.Take(takeCtx, connect.NewRequest(&enginev1.InboxTakeRequest{
		Login: inboxUser, Device: inboxDeviceA, Request: &orreryv1.InboxTakeRequest{},
	}))
	if err != nil {
		t.Fatalf("Take for %s: %v", inboxDeviceA, err)
	}
	if !take.Receive() {
		t.Fatalf("Take of %s sent no item: %v", inboxDeviceA, take.Err())
	}
	alert := take.Msg().GetResponse().GetAlert()
	if alert.GetId() != open[0].ID {
		t.Fatalf("Take of %s sent alert %q, want the routed alert %q", inboxDeviceA, alert.GetId(), open[0].ID)
	}
	if want := "pane:" + inboxHost + ":" + inboxPane; alert.GetKey() != want {
		t.Errorf("Take of %s sent an alert under key %q, want %q", inboxDeviceA, alert.GetKey(), want)
	}
	t.Logf("routed pane notice became alert %s; Take of %s sent it", open[0].ID, inboxDeviceA)

	list := exec.CommandContext(ctx, "go", "list", "-deps", "./cmd/orreryd")
	list.Dir = "../.."
	out, err := list.Output()
	if err != nil {
		t.Fatalf("go list -deps ./cmd/orreryd: %v", err)
	}
	deps := strings.Fields(string(out))
	if !slices.Contains(deps, "github.com/joshsymonds/orrery/internal/alertinbox") {
		t.Fatalf("go list -deps ./cmd/orreryd names %d packages and not the alert inbox, so it is not orreryd's list",
			len(deps))
	}
	if slices.Contains(deps, inappPackage) {
		t.Errorf("go list -deps ./cmd/orreryd names %s, want no in-app hub in the build", inappPackage)
	}
	t.Logf("go list -deps ./cmd/orreryd names %d packages, and %s is not one of them", len(deps), inappPackage)
}

// openAlertsOf returns the open alerts of st.
func openAlertsOf(t *testing.T, st *store.Store) []store.AlertRow {
	t.Helper()
	open, err := st.OpenAlerts(t.Context())
	if err != nil {
		t.Fatalf("list open alerts: %v", err)
	}
	return open
}

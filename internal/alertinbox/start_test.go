package alertinbox_test

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/alertinbox"
	"github.com/joshsymonds/orrery/internal/clientinbox"
	"github.com/joshsymonds/orrery/internal/clientinbox/clientinboxtest"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/notice"
)

func TestStartOnCancelledContextShowsOpenAlerts(t *testing.T) {
	t.Parallel()
	h := newHarness(t, webDevice)
	key := notice.Key{Alert: "disk-full"}
	h.raise(alertOf("n-open", key))

	// The restarted inbox runs over the same store and fakes.
	users := &clientinboxtest.Users{}
	users.SetUsers([]string{testOwner})
	restarted := alertinbox.New(alertinbox.Config{
		Host: testHost, Registry: h.registry, Queue: h.queue, Users: users, Store: h.store, Relay: h.relay,
		Now:    func() time.Time { return h.clock },
		After:  func(time.Duration, func()) func() bool { return func() bool { return false } },
		Logger: slog.New(slog.DiscardHandler),
	})
	t.Cleanup(restarted.Close)

	ctx, cancel := context.WithCancel(h.ctx)
	cancel()
	if err := restarted.Start(ctx); err != nil {
		t.Fatalf("Start on a cancelled context: %v", err)
	}
	listed, err := restarted.List(
		h.ctx, clientinbox.Caller{Login: testOwner, Device: webDevice}, &orreryv1.InboxListRequest{},
	)
	if err != nil {
		t.Fatalf("List after Start: %v", err)
	}
	if got := listed.GetAlerts(); len(got) != 1 || got[0].GetId() != "n-open" || got[0].GetKey() != "alert:disk-full" {
		t.Errorf("List after Start = %v, want the open alert n-open under alert:disk-full", got)
	}
}

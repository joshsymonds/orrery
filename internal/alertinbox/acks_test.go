package alertinbox_test

import (
	"testing"

	"github.com/joshsymonds/vada/internal/alertinbox"
	"github.com/joshsymonds/vada/internal/clientinbox"
	"github.com/joshsymonds/vada/internal/notice"
	"github.com/joshsymonds/vada/internal/push"
	"github.com/joshsymonds/vada/internal/store"
)

func TestAlertAckEarliestKept(t *testing.T) {
	t.Parallel()
	h := newHarness(t, webDevice)
	a := alertOf("n-ack", notice.Key{Alert: "ack"})
	h.raise(a)
	h.ack(webDevice, deliveredAck(a.ID, testStart+300))
	h.ack(webDevice, deliveredAck(a.ID, testStart+200))

	acks, err := h.store.AlertAcks(h.ctx, a.ID)
	if err != nil {
		t.Fatalf("AlertAcks: %v", err)
	}
	if len(acks) != 1 {
		t.Fatalf("%d ack rows for one device, want 1", len(acks))
	}
	if acks[0].Delivered != testStart+200 {
		t.Errorf("delivered = %d, want the earlier %d", acks[0].Delivered, testStart+200)
	}
}

func TestAlertSeenClearsAll(t *testing.T) {
	t.Parallel()
	h := newHarness(t, webDevice, phoneDevice, tabletDev)
	a := alertOf("n-seen", notice.Key{Alert: "seen"})
	h.raise(a)

	// The phone is pushed: its accepted push is seeded through the store, and the relay knows its subscription.
	const endpoint = "https://push.example/phone"
	h.relay.SetSubscriptions([]push.Subscription{{Endpoint: endpoint, P256dh: "p256dh-key", Auth: "auth-secret"}})
	if _, err := h.store.RecordAlertPush(h.ctx, store.AlertPushRow{
		Alert: a.ID, Device: phoneDevice, Endpoint: endpoint, Published: h.now(),
	}); err != nil {
		t.Fatalf("RecordAlertPush: %v", err)
	}
	if err := h.store.AcceptAlertPush(h.ctx, a.ID, phoneDevice, endpoint, h.now()); err != nil {
		t.Fatalf("AcceptAlertPush: %v", err)
	}

	h.ack(phoneDevice, deliveredAck(a.ID, 0))
	h.ack(webDevice, seenAck(a.ID, 0))

	cleared, ok := h.queuedItem(phoneDevice, clientinbox.ItemCleared, a.ID)
	if !ok || cleared.Settled {
		t.Errorf("phone was not queued the clear of %s, found %v", a.ID, ok)
	}
	if got := devicesOf(h.queuedOf(clientinbox.ItemCleared)); len(got) != 1 {
		t.Errorf("cleared items for devices %v, want the phone alone", got)
	}

	clears := h.relay.Clears()
	if len(clears) != 1 {
		t.Fatalf("relay sent %d clears, want one push clear for the pushed phone", len(clears))
	}
	if clears[0].Endpoint != endpoint || clears[0].Clear.ID != a.ID {
		t.Errorf("clear to %s for %q, want to %s for %s", clears[0].Endpoint, clears[0].Clear.ID, endpoint, a.ID)
	}

	item, ok := h.queuedItem(tabletDev, clientinbox.ItemAlert, a.ID)
	if !ok || !item.Settled {
		t.Errorf("tablet, which had not taken %s, has its alert item settled = %v, found %v", a.ID, item.Settled, ok)
	}
}

func TestAlertUnseenStays(t *testing.T) {
	t.Parallel()
	h := newHarness(t, webDevice)
	h.registry.SetForeground(webDevice, true)
	a := alertOf("n-unseen", notice.Key{Alert: "unseen"})
	h.raise(a)
	h.ack(webDevice, deliveredAck(a.ID, 0))
	h.advance(seenWindow + 1)

	listed := h.list(webDevice).GetAlerts()
	if len(listed) != 1 || listed[0].GetId() != a.ID {
		t.Fatalf("List after %v = %v, want the delivered alert %s", seenWindow, listed, a.ID)
	}
	if got := listed[0].GetSeen(); got != 0 {
		t.Errorf("seen = %d, want 0: no device saw it", got)
	}
	if pubs := h.relay.Publishes(); len(pubs) != 0 {
		t.Errorf("relay saw %d publishes for an alert a foreground device acked, want none", len(pubs))
	}
}

// TestAlertResolved checks that Resolve clears one alert and says whether the inbox took it, and that a repeat, or an
// alert no row holds, changes nothing.
func TestAlertResolved(t *testing.T) {
	t.Parallel()
	h := newHarness(t, webDevice)
	h.raise(alertOf("n-over", notice.Key{Alert: "over"}))
	h.raise(alertOf("n-open", notice.Key{Alert: "open"}))
	for _, id := range []string{"n-over", "n-over", "n-unknown"} {
		if taken, err := h.inbox.Resolve(h.ctx, id); err != nil || taken != (id == "n-over") {
			t.Fatalf("Resolve %s = %v, %v", id, taken, err)
		}
	}
	if open := h.list(webDevice).GetAlerts(); len(open) != 1 || open[0].GetId() != "n-open" {
		t.Fatalf("open alerts = %v, want only n-open", open)
	}
}

func TestLivePaneSeenAcrossDevices(t *testing.T) {
	t.Parallel()
	h := newHarness(t, webDevice, phoneDevice)
	key := notice.Key{Host: "node", Pane: "%3"}
	target := alertinbox.LivePaneTarget(key, "current", 10)
	a := alertOf(target.MintID(), key)
	h.raise(a)
	h.ack(phoneDevice, deliveredAck(a.ID, 0))
	for _, stale := range []alertinbox.SeenTarget{
		alertinbox.LivePaneTarget(key, "former", 10), alertinbox.LivePaneTarget(key, "current", 9), alertinbox.PaneTarget(key, "current"),
	} {
		h.inbox.SeenKey(h.ctx, stale, 10)
		if len(h.list(webDevice).GetAlerts()) != 1 {
			t.Fatal("delayed report cleared replacement")
		}
	}
	h.inbox.SeenKey(h.ctx, target, 10)
	for _, device := range []string{webDevice, phoneDevice} {
		if len(h.list(device).GetAlerts()) != 0 {
			t.Fatalf("matching open alert remains on %s", device)
		}
	}
	if _, ok := h.queuedItem(phoneDevice, clientinbox.ItemCleared, a.ID); !ok {
		t.Fatal("phone did not receive clear")
	}
}

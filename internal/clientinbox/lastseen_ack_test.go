package clientinbox_test

import (
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/clientinbox"
)

// TestDeviceLastSeenCoalescedByAck checks that the device's last seen is written by the acknowledgement and not by the
// device's reads or its open stream: while the stream stays open through many reads and keepalives, no TouchDevice and
// no AckDeviceItems write is made, and one AckThrough writes one AckDeviceItems, which sets the last seen to its time.
func TestDeviceLastSeenCoalescedByAck(t *testing.T) {
	t.Parallel()
	st := openInboxStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	fx := newInboxFixture(t, st, inboxRenderers())
	// The stream tracker is the real registry over the counting store, so a TouchDevice would show here. The fixture's
	// fake registry writes nothing, so it could not show one.
	registry := clientinbox.NewRegistry(fx.counting, fx.clock)
	queue := clientinbox.NewQueue(fx.counting, registry, registry, fx.clock, inboxRenderers())
	caller := clientinbox.Caller{Login: inboxLogin, Device: inboxDevice}
	registered := fx.clock.Now()
	items := []inboxItem{
		{kind: clientinbox.ItemAlert, id: "alert-1"},
		{kind: clientinbox.ItemReceipt, id: "msg-1"},
		{kind: clientinbox.ItemAlert, id: "alert-2"},
	}
	queueInboxItems(t, queue, items)
	stream := startTake(t, queue, caller)
	for i, item := range items {
		wantResponse(t, stream.receive(t), int64(i)+1, item)
	}

	// Each keepalive waits for the stream's timer to be armed, then advances the fake clock to fire it. The stream sends
	// a keepalive and reads the device's items again, so each round is one more read of the device while it is open.
	for range 3 {
		d := <-fx.clock.armed
		if d != clientinbox.Keepalive {
			t.Fatalf("stream waited %v, want Keepalive %v", d, clientinbox.Keepalive)
		}
		fx.clock.Advance(d)
		if resp := stream.receive(t); !resp.GetNone() {
			t.Fatalf("response = %v, want a keepalive", resp)
		}
	}
	for range 50 {
		if _, err := registry.User(t.Context(), inboxDevice); err != nil {
			t.Fatalf("User: %v", err)
		}
		if _, err := registry.Foreground(t.Context(), inboxDevice); err != nil {
			t.Fatalf("Foreground: %v", err)
		}
	}
	if calls := fx.counting.Calls(); calls.TouchDevice != 0 || calls.AckDeviceItems != 0 {
		t.Fatalf("writes while the stream is open = %+v, want no TouchDevice and no AckDeviceItems", calls)
	}

	ackAt := fx.clock.Now()
	if err := queue.AckThrough(t.Context(), caller, 3); err != nil {
		t.Fatalf("AckThrough(3): %v", err)
	}
	if calls := fx.counting.Calls(); calls.AckDeviceItems != 1 || calls.TouchDevice != 0 {
		t.Fatalf("writes after the ack = %+v, want one AckDeviceItems and no TouchDevice", calls)
	}
	row, err := st.Device(t.Context(), inboxDevice)
	if err != nil {
		t.Fatalf("Device: %v", err)
	}
	if !row.LastSeen.Equal(ackAt) {
		t.Fatalf("last seen after the ack = %v, want the ack's time %v", row.LastSeen, ackAt)
	}
	if !row.LastSeen.After(registered) {
		t.Fatalf("last seen after the ack = %v, want later than the registration at %v", row.LastSeen, registered)
	}

	// Ending the stream writes the last seen once more, so the zero TouchDevice count above is a count that works.
	stream.stop(t)
	if touches := fx.counting.Calls().TouchDevice; touches != 1 {
		t.Fatalf("TouchDevice calls after the stream ended = %d, want 1", touches)
	}
}

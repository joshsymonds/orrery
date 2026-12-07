package clientinbox_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	"github.com/joshsymonds/orrery/internal/clientinbox/clientinboxtest"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// TestClientInboxInterfaces checks the fakes and the empty implementations against the Registry and Queue interfaces,
// and the behavior the fakes and the empty ones promise.
func TestClientInboxInterfaces(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("the fakes and the empty implementations meet both interfaces", func(t *testing.T) {
		t.Parallel()
		registries := []struct {
			name     string
			registry clientinbox.Registry
		}{
			{name: "clientinbox.EmptyRegistry", registry: clientinbox.EmptyRegistry{}},
			{name: "clientinboxtest.NewRegistry", registry: clientinboxtest.NewRegistry()},
		}
		for _, c := range registries {
			stop := c.registry.Listen(func(clientinbox.RegistryEvent) {})
			if stop == nil {
				t.Errorf("%s.Listen returned a nil stop, want a stop function", c.name)
				continue
			}
			stop()
		}

		queues := []struct {
			name  string
			queue clientinbox.Queue
		}{
			{name: "clientinbox.EmptyQueue", queue: clientinbox.EmptyQueue{}},
			{name: "clientinboxtest.NewQueue", queue: clientinboxtest.NewQueue()},
		}
		for _, c := range queues {
			stop := c.queue.Listen(func(clientinbox.Acked) {})
			if stop == nil {
				t.Errorf("%s.Listen returned a nil stop, want a stop function", c.name)
				continue
			}
			stop()
		}
	})

	t.Run(
		"a fake queue records its items, settles one and tells its listener of an acknowledgement",
		func(t *testing.T) {
			t.Parallel()
			queue := clientinboxtest.NewQueue()
			var acks []clientinbox.Acked
			stop := queue.Listen(func(a clientinbox.Acked) { acks = append(acks, a) })
			defer stop()

			want := []clientinboxtest.QueuedItem{
				{Seq: 1, Item: clientinbox.Item{Device: "dev-1", Kind: clientinbox.ItemAlert, Item: "alert-1"}},
				{Seq: 2, Item: clientinbox.Item{Device: "dev-1", Kind: clientinbox.ItemReceipt, Item: "msg-1"}},
				{Seq: 3, Item: clientinbox.Item{Device: "dev-2", Kind: clientinbox.ItemAlert, Item: "alert-2"}},
			}
			for i, item := range want {
				seq, err := queue.Queue(ctx, item.Item.Device, item.Item.Kind, item.Item.Item)
				if err != nil || seq != item.Seq {
					t.Fatalf("Queue #%d = (%d, %v), want (%d, nil)", i, seq, err, item.Seq)
				}
			}
			if got := queue.Items(); !reflect.DeepEqual(got, want) {
				t.Fatalf("Items() = %+v, want %+v", got, want)
			}

			if err := queue.Settle(ctx, "dev-1", clientinbox.ItemAlert, "alert-1"); err != nil {
				t.Fatalf("Settle(alert-1) = %v, want nil", err)
			}
			if err := queue.Settle(ctx, "dev-1", clientinbox.ItemAlert, "missing"); err == nil {
				t.Errorf("Settle of an item never queued = nil, want an error")
			}
			if got := queue.Items(); !got[0].Settled || got[1].Settled || got[2].Settled {
				t.Fatalf("after Settle(alert-1), settled = %v %v %v, want true false false",
					got[0].Settled, got[1].Settled, got[2].Settled)
			}

			if err := queue.Ack(ctx, "dev-1", 2); err != nil {
				t.Fatalf("Ack(dev-1, 2) = %v, want nil", err)
			}
			wantAck := []clientinbox.Acked{{
				Device:  "dev-1",
				Through: 2,
				Items:   []clientinbox.Item{{Device: "dev-1", Kind: clientinbox.ItemReceipt, Item: "msg-1"}},
			}}
			if !reflect.DeepEqual(acks, wantAck) {
				t.Errorf("listener got %+v, want %+v: the settled item is not covered, and dev-2 is not", acks, wantAck)
			}
		},
	)

	t.Run("a fake registry tells its listener of a stream's end and of a foreground change", func(t *testing.T) {
		t.Parallel()
		registry := clientinboxtest.NewRegistry()
		registry.SetDevice(&orreryv1.Device{Id: "dev-1", User: "owner@example.com"})
		var events []clientinbox.RegistryEvent
		stop := registry.Listen(func(e clientinbox.RegistryEvent) { events = append(events, e) })
		defer stop()

		registry.EndStream("dev-1")
		registry.SetForeground("dev-1", true)
		want := []clientinbox.RegistryEvent{
			{Device: "dev-1", StreamEnded: true},
			{Device: "dev-1", Foreground: true, ForegroundChanged: true},
		}
		if !reflect.DeepEqual(events, want) {
			t.Fatalf("listener got %+v, want %+v", events, want)
		}

		devices, err := registry.Devices(ctx, "owner@example.com")
		if err != nil || len(devices) != 1 || devices[0].GetId() != "dev-1" {
			t.Errorf("Devices(owner) = (%v, %v), want dev-1", devices, err)
		}
		if user, err := registry.User(ctx, "dev-1"); err != nil || user != "owner@example.com" {
			t.Errorf("User(dev-1) = (%q, %v), want owner@example.com", user, err)
		}
		if fg, err := registry.Foreground(ctx, "dev-1"); err != nil || !fg {
			t.Errorf("Foreground(dev-1) = (%v, %v), want true", fg, err)
		}
	})

	t.Run("the empty registry and queue know no device and keep no item", func(t *testing.T) {
		t.Parallel()
		var registry clientinbox.Registry = clientinbox.EmptyRegistry{}
		devices, err := registry.Devices(ctx, "owner@example.com")
		if err != nil || len(devices) != 0 {
			t.Errorf("Devices = (%v, %v), want no device and nil", devices, err)
		}
		if _, err := registry.User(ctx, "dev-1"); !errors.Is(err, clientinbox.ErrNoDevice) {
			t.Errorf("User = %v, want ErrNoDevice", err)
		}
		if _, err := registry.Foreground(ctx, "dev-1"); !errors.Is(err, clientinbox.ErrNoDevice) {
			t.Errorf("Foreground = %v, want ErrNoDevice", err)
		}

		var queue clientinbox.Queue = clientinbox.EmptyQueue{}
		var acks int
		stop := queue.Listen(func(clientinbox.Acked) { acks++ })
		seq, err := queue.Queue(ctx, "dev-1", clientinbox.ItemAlert, "alert-1")
		if !errors.Is(err, clientinbox.ErrNoDevice) || seq != 0 {
			t.Errorf("Queue = (%d, %v), want (0, ErrNoDevice): nothing is kept", seq, err)
		}
		if err := queue.Settle(
			ctx,
			"dev-1",
			clientinbox.ItemAlert,
			"alert-1",
		); !errors.Is(
			err,
			clientinbox.ErrNoDevice,
		) {
			t.Errorf("Settle = %v, want ErrNoDevice", err)
		}
		if err := queue.Ack(ctx, "dev-1", 1); !errors.Is(err, clientinbox.ErrNoDevice) {
			t.Errorf("Ack = %v, want ErrNoDevice", err)
		}
		stop()
		if acks != 0 {
			t.Errorf("empty queue told a listener of %d acknowledgements, want none", acks)
		}
	})
}

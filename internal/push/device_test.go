package push_test

import (
	"errors"
	"testing"

	"github.com/joshsymonds/orrery/internal/push"
)

// TestStoreDeviceSubscription checks that a subscription keeps the device it was added with, that Attach sets the
// device of a stored endpoint, that DeviceEndpoint finds the endpoint of each device, and that Attach refuses an
// endpoint no subscription is stored for.
func TestStoreDeviceSubscription(t *testing.T) {
	t.Parallel()
	store, _ := newTestStore(t)
	p256dh, auth := testKeys(t)
	added := push.Subscription{Endpoint: testEndpoint(), P256dh: p256dh, Auth: auth, Device: "synthetic-device-a"}
	if err := store.Add(added); err != nil {
		t.Fatalf("Add: %v", err)
	}

	subs := mustList(t, store)
	if len(subs) != 1 || subs[0] != added {
		t.Fatalf("List = %+v, want [%+v] with its device kept", subs, added)
	}
	if got, err := store.DeviceEndpoint("synthetic-device-a"); err != nil || got != added.Endpoint {
		t.Fatalf("DeviceEndpoint(device a) = %q, %v; want %q", got, err, added.Endpoint)
	}
	if got, err := store.DeviceEndpoint("synthetic-device-b"); err != nil || got != "" {
		t.Fatalf("DeviceEndpoint(device b) = %q, %v; want no endpoint", got, err)
	}
	otherEndpoint := "https://" + push.DefaultPushHost + "/synthetic-other-topic"
	otherP256dh, otherAuth := testKeys(t)
	if err := store.Add(push.Subscription{Endpoint: otherEndpoint, P256dh: otherP256dh, Auth: otherAuth}); err != nil {
		t.Fatalf("Add other: %v", err)
	}
	if got, err := store.DeviceEndpoint(""); err != nil || got != "" {
		t.Fatalf("DeviceEndpoint(no device) with an unattached subscription = %q, %v; want no endpoint", got, err)
	}
	if err := store.Attach(otherEndpoint, "synthetic-device-b"); err != nil {
		t.Fatalf("Attach: %v", err)
	}
	if got, err := store.DeviceEndpoint("synthetic-device-b"); err != nil || got != otherEndpoint {
		t.Fatalf("DeviceEndpoint(device b) after Attach = %q, %v; want %q", got, err, otherEndpoint)
	}
	for _, sub := range mustList(t, store) {
		if sub.Endpoint == otherEndpoint && sub.Device != "synthetic-device-b" {
			t.Fatalf("stored device of attached endpoint = %q, want synthetic-device-b", sub.Device)
		}
	}

	unknown := "https://" + push.DefaultPushHost + "/synthetic-unknown-topic"
	if err := store.Attach(unknown, "synthetic-device-c"); !errors.Is(err, push.ErrNotRegistered) {
		t.Fatalf("Attach of an unknown endpoint = %v, want ErrNotRegistered", err)
	}
	if got := mustList(t, store); len(got) != 2 {
		t.Fatalf("List after refused Attach has %d subscriptions, want 2", len(got))
	}
}

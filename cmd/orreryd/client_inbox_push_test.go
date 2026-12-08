package main

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	"github.com/joshsymonds/orrery/internal/clientinbox/clientinboxtest"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/store"
)

// TestDeviceForgottenKeepsSubscription checks that a tidy tick forgets a device with its items but leaves the device's
// push subscription in the push store, and that the subscription is still pushed to: a Publish after the tidy POSTs the
// notification to the subscription's endpoint once.
func TestDeviceForgottenKeepsSubscription(t *testing.T) {
	ctx := t.Context()
	st := openPaneStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	if _, err := st.RegisterDevice(ctx, inboxDevice, inboxLogin, "web", "laptop", inboxStart()); err != nil {
		t.Fatalf("register device %s: %v", inboxDevice, err)
	}
	if _, err := st.QueueDeviceItem(ctx, inboxDevice, "alert", inboxItem, inboxStart()); err != nil {
		t.Fatalf("queue alert for %s: %v", inboxDevice, err)
	}

	// The push endpoint is a TLS server that counts each POST it receives.
	var posts atomic.Int32
	endpoint := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			posts.Add(1)
		}
		w.WriteHeader(http.StatusCreated)
	}))
	t.Cleanup(endpoint.Close)

	// The subscription's keys are a P-256 public key and an auth secret, as a browser gives them.
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate P-256 key: %v", err)
	}
	authSecret := make([]byte, 16)
	if _, err := rand.Read(authSecret); err != nil {
		t.Fatalf("generate auth secret: %v", err)
	}
	pushStore, err := push.NewStore(filepath.Join(t.TempDir(), "push.json"), []string{"127.0.0.1"})
	if err != nil {
		t.Fatalf("push store: %v", err)
	}
	if err := pushStore.Add(push.Subscription{
		Endpoint: endpoint.URL + "/topic",
		P256dh:   base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes()),
		Auth:     base64.RawURLEncoding.EncodeToString(authSecret),
		Device:   inboxDevice,
	}); err != nil {
		t.Fatalf("add push subscription for %s: %v", inboxDevice, err)
	}

	clock := clientinboxtest.NewClock(inboxStart())
	clock.Advance(store.EventRetention + time.Minute)
	logger := slog.New(slog.DiscardHandler)
	registry := clientinbox.NewRegistry(st, clock)
	notices := notice.New(inboxHost, nil, clock.Now, logger)

	tidyCtx, stop := context.WithCancel(ctx)
	ticks := make(chan time.Time)
	tidied := startTidy(tidyCtx, st, notices, registry, ticks, logger, true)
	ticks <- clock.Now()
	// The tidy takes this second send only once the first tick's prune and tidy have returned, so the wait is on the
	// tidy's own progress and not on a delay.
	ticks <- clock.Now()
	stop()
	<-tidied

	if _, err := st.Device(ctx, inboxDevice); !errors.Is(err, store.ErrDeviceNotFound) {
		t.Fatalf("device %s after the tidy: err %v, want ErrDeviceNotFound", inboxDevice, err)
	}
	items, err := st.DeviceItems(ctx, inboxDevice, 0, 10)
	if err != nil {
		t.Fatalf("read items of %s: %v", inboxDevice, err)
	}
	if len(items) != 0 {
		t.Fatalf("%d items of forgotten device %s remain, want none", len(items), inboxDevice)
	}

	subs, err := pushStore.List()
	if err != nil {
		t.Fatalf("list push subscriptions: %v", err)
	}
	if len(subs) != 1 || subs[0].Device != inboxDevice {
		t.Fatalf("push subscriptions after the tidy = %+v, want one for forgotten device %s", subs, inboxDevice)
	}

	publisher, err := push.NewPublisher(pushStore, endpoint.Client(), nil)
	if err != nil {
		t.Fatalf("NewPublisher: %v", err)
	}
	note := push.Notification{Host: inboxHost, Pane: "pane-1", Summary: "still here"}
	if err := publisher.Publish(ctx, note); err != nil {
		t.Fatalf("Publish to the forgotten device's subscription: %v", err)
	}
	if n := posts.Load(); n != 1 {
		t.Fatalf("endpoint received %d POSTs, want 1", n)
	}
}

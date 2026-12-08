package alertinbox_test

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/alertinbox"
	"github.com/joshsymonds/orrery/internal/clientinbox/clientinboxtest"
	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/notice"
)

// shownPages is a Pages that records the keys it is shown, so a test sees which open alerts a start showed.
type shownPages struct {
	mu   sync.Mutex
	keys []notice.Key
}

func (p *shownPages) Show(key notice.Key, _ deskstream.Notice) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.keys = append(p.keys, key)
}

func (p *shownPages) End(notice.Key) {}

func (p *shownPages) shown() []notice.Key {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.keys)
}

func TestStartOnCancelledContextShowsOpenAlerts(t *testing.T) {
	t.Parallel()
	h := newHarness(t, webDevice)
	key := notice.Key{Alert: "disk-full"}
	h.raise(alertOf("n-open", key))

	// The restarted inbox runs over the same store and fakes, with pages that record what it shows.
	users := &clientinboxtest.Users{}
	users.SetUsers([]string{testOwner})
	pages := &shownPages{}
	restarted := alertinbox.New(alertinbox.Config{
		Host: testHost, Registry: h.registry, Queue: h.queue, Users: users, Store: h.store, Relay: h.relay,
		Pages: pages, Now: func() time.Time { return h.clock },
		After:  func(time.Duration, func()) func() bool { return func() bool { return false } },
		Logger: slog.New(slog.DiscardHandler),
	})
	t.Cleanup(restarted.Close)

	ctx, cancel := context.WithCancel(h.ctx)
	cancel()
	if err := restarted.Start(ctx); err != nil {
		t.Fatalf("Start on a cancelled context: %v", err)
	}
	if got := pages.shown(); !slices.Equal(got, []notice.Key{key}) {
		t.Errorf("pages showed %v, want the open alert's key %v", got, key)
	}
}

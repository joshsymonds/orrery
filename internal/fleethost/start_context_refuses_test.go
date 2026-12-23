package fleethost_test

import (
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/startctx"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// TestStartContextRefusesHostOp checks that a host op under a context the start marks answers at once with an error that matches
// holderhost.ErrUnreachable and names the host and the kind of its Work, that the Keeper queues nothing for the host, and that the
// Keeper reports the refusal once. The op is Git, whose Work is of the git kind.
func TestStartContextRefusesHostOp(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	st, err := store.Open(t.Context(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	type refusal struct {
		host string
		kind string
	}
	refusals := make(chan refusal, 16)
	keeper := fleetctl.New(fleetctl.Config{
		Store:  st,
		Now:    func() time.Time { return time.Unix(1700005000, 0) },
		Logger: slog.New(slog.DiscardHandler),
		StartAwait: func(host, kind string) {
			refusals <- refusal{host: host, kind: kind}
		},
	})

	ctx, _ := startctx.Begin(t.Context())
	answers := make(chan error, 1)
	go func() {
		_, opErr := newHost(keeper).Exec().Git(ctx, hostexec.GitCall{Dir: "/", Args: []string{"status"}})
		answers <- opErr
	}()
	var got error
	select {
	case got = <-answers:
	case <-time.After(30 * time.Second):
		t.Fatal("Git did not answer: a host op under the start context answers at once")
	}

	if !errors.Is(got, holderhost.ErrUnreachable) {
		t.Fatalf("Git error = %v, want one matching holderhost.ErrUnreachable", got)
	}
	for _, name := range []string{"h1", "git"} {
		if !strings.Contains(got.Error(), name) {
			t.Fatalf("Git error = %v, want it to name %q", got, name)
		}
	}
	select {
	case r := <-refusals:
		if r != (refusal{host: "h1", kind: "git"}) {
			t.Fatalf("StartAwait was called with %v, want host h1 and kind git", r)
		}
	default:
		t.Fatal("StartAwait was not called for the refusal")
	}
	select {
	case r := <-refusals:
		t.Fatalf("StartAwait was called again with %v, want one report", r)
	default:
	}
	items, err := st.UnsettledWork(t.Context(), "h1")
	if err != nil {
		t.Fatalf("UnsettledWork h1: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("inbox of h1 holds %d unsettled items, want none: a refused op queues no Work", len(items))
	}
}

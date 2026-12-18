package store_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

func TestRoutesSnapshotGivesRoutesAndTokens(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openLLMStore(t, path)
	addRouteAccounts(t, s)
	// No context in fullRoutes names acct-gamma, so its token must not come back.
	if _, err := s.AddAccount(ctx, store.NewAccount{
		ID: "acct-gamma", Name: "Gamma", Provider: "example-provider", Token: "example-token-gamma",
		Created: 1700000300,
	}); err != nil {
		t.Fatalf("AddAccount acct-gamma: %v", err)
	}
	reg := fullRoutes()
	if err := s.ReplaceRoutes(ctx, reg); err != nil {
		t.Fatalf("ReplaceRoutes: %v", err)
	}
	// No default is stored yet, so the snapshot names none.
	unset, err := store.NewReader(path).RoutesSnapshot(ctx)
	if err != nil {
		t.Fatalf("RoutesSnapshot before a default: %v", err)
	}
	if unset.Default != "" {
		t.Errorf("RoutesSnapshot.Default before a default is stored = %q; want none", unset.Default)
	}

	setDefaultRow(t, path, "acct-beta")
	before, err := os.ReadFile(path + ".postgres")
	if err != nil {
		t.Fatalf("read locator file: %v", err)
	}

	got, err := store.NewReader(path).RoutesSnapshot(ctx)
	if err != nil {
		t.Fatalf("RoutesSnapshot: %v", err)
	}
	if !reflect.DeepEqual(got.Routes, reg) {
		t.Errorf("RoutesSnapshot.Routes = %+v; want %+v", got.Routes, reg)
	}
	if got.Default != "acct-beta" {
		t.Errorf("RoutesSnapshot.Default = %q; want the stored default acct-beta", got.Default)
	}

	after, err := os.ReadFile(path + ".postgres")
	if err != nil {
		t.Fatalf("read locator file after RoutesSnapshot: %v", err)
	}
	if !bytes.Equal(before, after) {
		t.Error("RoutesSnapshot changed the locator file's bytes")
	}
}

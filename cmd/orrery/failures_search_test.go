package main

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// The repositories the search tests record under, and the unix second their records are made at.
const (
	searchTestRepo  = "/work/search-ledger"
	searchTestOther = "/work/search-other"
	searchTestUnix  = 1_764_583_200
)

// startSearchRig opens a temp store and serves orreryd's own Failures service over it on a session socket in a temp
// directory. It returns the store, and the daemon socket path that `--socket` names, beside which the session socket
// lies. The serving and the store end at cleanup.
func startSearchRig(t *testing.T) (*store.Store, string) {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "orrery.db")
	storetest.Seed(t, dbPath)
	st, err := store.Open(t.Context(), dbPath, storetest.NoSync())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("store Close: %v", err)
		}
	})
	ln, err := enginehost.Listen(filepath.Join(dir, "sessions.sock"))
	if err != nil {
		t.Fatalf("enginehost.Listen: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- enginehost.ServeWith(ctx, ln, enginehost.ServeConfig{Failures: st}) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("ServeWith after cleanup: %v", err)
		}
	})
	return st, filepath.Join(dir, "orreryd.sock")
}

// recordSearchItem records an upkeep occurrence of a failure of test in pkg under repository, described by
// description, and returns its item's id.
func recordSearchItem(t *testing.T, st *store.Store, repository, pkg, test, description string) int64 {
	t.Helper()
	identity := store.FailureIdentity{
		Package: pkg, Test: test, Kind: store.FailureKindAssertion, Description: description,
	}
	if err := st.RecordFailure(t.Context(), store.FailureRecord{
		Repository: repository, Source: "upkeep:" + test, Commit: "c0ffee", Ruling: store.FailureRulingUpkeep,
		Identity: identity,
	}, time.Unix(searchTestUnix, 0)); err != nil {
		t.Fatalf("RecordFailure %s: %v", test, err)
	}
	items, err := st.FailureItems(t.Context(), store.FailureFilter{Repository: repository, Search: test})
	if err != nil || len(items) != 1 {
		t.Fatalf("items of %s = %+v, %v; want one", test, items, err)
	}
	return items[0].ID
}

// TestTriageLedgerSlice_CLISearchPrintsMatchingOpenItems runs `orrery failures --repository PATH --open --search WORD`
// against orreryd's Failures service over a store: it prints only the open items of PATH whose package, test, file,
// sign, kind or description holds WORD, compared without case, each on its line with its description indented under
// it. A closed item that matches, an open item that does not, and a matching item of another repository are not
// printed.
func TestTriageLedgerSlice_CLISearchPrintsMatchingOpenItems(t *testing.T) {
	t.Parallel()
	st, daemon := startSearchRig(t)
	inDescription := recordSearchItem(t, st, searchTestRepo, "internal/alpha", "TestAlpha",
		"waits on the Socket\n\tforever")
	inPackage := recordSearchItem(t, st, searchTestRepo, "internal/socketd", "TestBeta", "wrong count")
	closed := recordSearchItem(t, st, searchTestRepo, "internal/gamma", "TestGamma", "socket closed early")
	recordSearchItem(t, st, searchTestRepo, "internal/delta", "TestDelta", "does not build")
	recordSearchItem(t, st, searchTestOther, "internal/epsilon", "TestEpsilon", "socket in another repository")
	if err := st.SetFailure(t.Context(), closed, store.FailureStateChange{State: store.FailureClosed, Words: "fixed"},
		time.Unix(searchTestUnix+1, 0)); err != nil {
		t.Fatalf("SetFailure: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := run(
		[]string{"--socket", daemon, "failures", "--repository", searchTestRepo, "--open", "--search", "SOCKET"},
		nil,
		&stdout,
		&stderr,
		envFrom(nil),
	)
	if code != exitOK {
		t.Fatalf("search exit status %d, want %d; stderr %q", code, exitOK, stderr.String())
	}
	when := time.Unix(searchTestUnix, 0).UTC().Format(time.RFC3339)
	want := fmt.Sprintf("%d internal/socketd TestBeta - assertion open 1 - upkeep %s\n", inPackage, when) +
		"  description wrong count\n" +
		fmt.Sprintf("%d internal/alpha TestAlpha - assertion open 1 - upkeep %s\n", inDescription, when) +
		"  description waits on the Socket forever\n"
	if got := stdout.String(); got != want {
		t.Errorf("search stdout:\n%s\nwant:\n%s", got, want)
	}
}

// TestTriageLedgerSlice_CLIListFlagsAreUsage: --search wants a word, and an argument after the flags is a usage error,
// exiting 2.
func TestTriageLedgerSlice_CLIListFlagsAreUsage(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{"failures", "--search"},
		{"failures", "--open", "extra"},
		{"failures", "--open=maybe"},
	} {
		if _, err := parseFailures(args[1:]); err == nil {
			t.Errorf("parseFailures(%q) = nil error, want a usage error", args[1:])
		}
	}
	cmd, err := parseFailures([]string{"--repository", searchTestRepo, "--open", "--search", "word"})
	if err != nil {
		t.Fatalf("parseFailures: %v", err)
	}
	if req := cmd.list; req.GetRepository() != searchTestRepo || !req.GetOpen() || req.GetSearch() != "word" {
		t.Errorf("listing request = %+v, want repository %s, open and search word", req, searchTestRepo)
	}
}

package main

import (
	"bytes"
	"context"
	"maps"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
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

// TestTriageLedgerSlice_CLISearchPrintsMatchingOpenItems runs `orrery tool failure_list` with repository, open and
// search against orreryd's Failures service over a store: it lists only the open items of the repository whose package,
// test, file, sign, kind or description holds the search text, compared without case, each with its description. A
// closed item that matches, an open item that does not, and a matching item of another repository are not listed.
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
	code := runWithClock(
		[]string{"--socket", daemon, "tool", "failure_list"},
		toolStdin(t, `{"repository":"`+searchTestRepo+`","open":true,"search":"SOCKET"}`),
		&stdout, &stderr, envFrom(nil), newHoldClock(),
	)
	if code != exitOK {
		t.Fatalf("failure_list exit status %d, want %d; stderr %q", code, exitOK, stderr.String())
	}
	var listed v1.ListFailuresResponse
	if err := protojson.Unmarshal(stdout.Bytes(), &listed); err != nil {
		t.Fatalf("decode failure_list %q: %v", stdout.String(), err)
	}
	got := make(map[int64]string, len(listed.GetItems()))
	for _, item := range listed.GetItems() {
		got[item.GetId()] = item.GetIdentity().GetDescription()
	}
	want := map[int64]string{inPackage: "wrong count", inDescription: "waits on the Socket\n\tforever"}
	if len(listed.GetItems()) != len(want) || !maps.Equal(got, want) {
		t.Errorf("failure_list items (id: description) = %v, want %v; stdout %q", got, want, stdout.String())
	}
}

// TestTriageLedgerSlice_CLIListFlagsAreUsage: failure_list takes its arguments as one JSON object on stdin, so an
// argument after its name is refused with a usage error, exit 2, its text on stderr, and nothing is written to stdout.
func TestTriageLedgerSlice_CLIListFlagsAreUsage(t *testing.T) {
	t.Parallel()
	daemon := filepath.Join(t.TempDir(), "orreryd.sock")
	for _, args := range [][]string{
		{"failure_list", "--search"},
		{"failure_list", "extra"},
	} {
		var stdout, stderr bytes.Buffer
		code := runWithClock(
			append([]string{"--socket", daemon, "tool"}, args...), toolStdin(t, "{}"),
			&stdout, &stderr, envFrom(nil), newHoldClock(),
		)
		if code != exitUsage {
			t.Errorf("tool %v exit status %d, want %d", args, code, exitUsage)
		}
		want := "tool failure_list: takes its arguments as one JSON object on stdin"
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("tool %v stderr %q, want it to hold %q", args, stderr.String(), want)
		}
		if stdout.Len() != 0 {
			t.Errorf("tool %v stdout %q, want none", args, stdout.String())
		}
	}
}

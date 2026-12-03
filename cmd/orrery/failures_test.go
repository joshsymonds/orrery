package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// fakeFailureMissing is the message the fake Failures service refuses an item it does not hold with.
const fakeFailureMissing = "fake failures has no such item"

// fakeFailures is an in-process Failures service for the failures tests. It answers ListFailures with the items of the
// repository the call names, or with all of them when it names none; GetFailure with item and its occurrences; and
// ReopenFailure with reopened. A call for an item other than item is refused as not found. Each call is recorded as
// text.
type fakeFailures struct {
	items       []*v1.FailureItem
	item        *v1.FailureItem
	occurrences []*v1.FailureOccurrence
	reopened    *v1.FailureItem

	mu    sync.Mutex
	calls []string
}

// received returns the calls the fake has received, in order.
func (f *fakeFailures) received() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

// record appends call to the calls the fake has received.
func (f *fakeFailures) record(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
}

// SetFailure answers every set as unimplemented: the fake serves no state change.
func (f *fakeFailures) SetFailure(
	_ context.Context,
	_ *connect.Request[v1.SetFailureRequest],
) (*connect.Response[v1.SetFailureResponse], error) {
	return nil, connect.NewError(connect.CodeUnimplemented, errors.New("fake failures does not set failures"))
}

// ListFailures implements enginev1connect.FailuresHandler.
func (f *fakeFailures) ListFailures(
	_ context.Context,
	req *connect.Request[v1.ListFailuresRequest],
) (*connect.Response[v1.ListFailuresResponse], error) {
	repository := req.Msg.GetRepository()
	f.record(fmt.Sprintf("list repository=%q", repository))
	items := make([]*v1.FailureItem, 0, len(f.items))
	for _, item := range f.items {
		if repository == "" || item.GetRepository() == repository {
			items = append(items, item)
		}
	}
	return connect.NewResponse(&v1.ListFailuresResponse{Items: items}), nil
}

// GetFailure implements enginev1connect.FailuresHandler.
func (f *fakeFailures) GetFailure(
	_ context.Context,
	req *connect.Request[v1.GetFailureRequest],
) (*connect.Response[v1.GetFailureResponse], error) {
	f.record(fmt.Sprintf("get item=%d", req.Msg.GetItem()))
	if req.Msg.GetItem() != f.item.GetId() {
		return nil, connect.NewError(connect.CodeNotFound, errors.New(fakeFailureMissing))
	}
	return connect.NewResponse(&v1.GetFailureResponse{Item: f.item, Occurrences: f.occurrences}), nil
}

// ReopenFailure implements enginev1connect.FailuresHandler.
func (f *fakeFailures) ReopenFailure(
	_ context.Context,
	req *connect.Request[v1.ReopenFailureRequest],
) (*connect.Response[v1.ReopenFailureResponse], error) {
	f.record(fmt.Sprintf("reopen item=%d words=%q", req.Msg.GetItem(), req.Msg.GetWords()))
	if req.Msg.GetItem() != f.item.GetId() {
		return nil, connect.NewError(connect.CodeNotFound, errors.New(fakeFailureMissing))
	}
	return connect.NewResponse(&v1.ReopenFailureResponse{Item: f.reopened}), nil
}

// serveFailures serves fake as Failures on the session socket beside a daemon socket in a temporary directory. It
// returns the daemon socket path that `--socket` names. The server is closed at cleanup.
func serveFailures(t *testing.T, fake *fakeFailures) string {
	t.Helper()
	daemon := filepath.Join(t.TempDir(), "orreryd.sock")
	ln, err := net.Listen("unix", protocol.SessionSocketPath(daemon))
	if err != nil {
		t.Fatalf("listen on the session socket: %v", err)
	}
	mux := http.NewServeMux()
	path, handler := enginev1connect.NewFailuresHandler(fake)
	mux.Handle(path, handler)
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		if err := srv.Close(); err != nil {
			t.Errorf("close failures server: %v", err)
		}
	})
	return daemon
}

// failureTestTime returns the unix seconds of 2026-12-01 at hour o'clock UTC, the time the fixtures report.
func failureTestTime(hour int) int64 {
	return time.Date(2026, time.December, 1, hour, 0, 0, 0, time.UTC).Unix()
}

// ledgerFixtureItems returns the ledger items the listing test's fake holds, most recently changed first. Items one and
// three are in repoA and item two in repoB, so the listing in the order orreryd gives interleaves them.
func ledgerFixtureItems(repoA, repoB string) []*v1.FailureItem {
	fooTest := &v1.FailureIdentity{
		Package: "orrery/internal/x", Test: "TestFoo", File: "foo_test.go", Kind: "assertion",
	}
	buildSign := &v1.FailureIdentity{Package: "pkg/b", Sign: "exit-2", Kind: "build"}
	barSign := &v1.FailureIdentity{Package: "orrery/internal/y", Test: "TestBar", Sign: "SIG-7", Kind: "assertion"}
	return []*v1.FailureItem{
		{
			Id: 1, Repository: repoA, Identity: fooTest, State: "open", OccurrenceCount: 2,
			Newest: &v1.FailureOccurrence{Epic: "EPIC-1", Ruling: "fix", Created: failureTestTime(10)},
		},
		{
			Id: 2, Repository: repoB, Identity: buildSign, State: "set_aside", OccurrenceCount: 1,
			Newest: &v1.FailureOccurrence{Epic: "EPIC-2", Created: failureTestTime(9)},
		},
		{
			Id: 3, Repository: repoA, Identity: barSign, State: "closed", OccurrenceCount: 1,
			Newest: &v1.FailureOccurrence{Epic: "EPIC-3", Created: failureTestTime(8)},
		},
	}
}

// TestFailureLedgerReads_CLIList lists the ledger with and without --repository. Without it, each repository's items
// are written under its path, and with it only that repository's items are written, with no path line.
func TestFailureLedgerReads_CLIList(t *testing.T) {
	t.Parallel()
	repoA, err := filepath.Abs("repo-a")
	if err != nil {
		t.Fatalf("absolute path of repo-a: %v", err)
	}
	repoB, err := filepath.Abs("repo-b")
	if err != nil {
		t.Fatalf("absolute path of repo-b: %v", err)
	}
	fake := &fakeFailures{items: ledgerFixtureItems(repoA, repoB)}
	daemon := serveFailures(t, fake)

	var all bytes.Buffer
	res := awaitOrrery(t, startOrrery(t, &all, "--socket", daemon, "failures"))
	if res.code != exitOK {
		t.Fatalf("listing exit status %d, want %d; stderr %q", res.code, exitOK, res.stderr)
	}
	wantAll := repoA + "\n" +
		"1 orrery/internal/x TestFoo foo_test.go assertion open 2 EPIC-1 fix 2026-12-01T10:00:00Z\n" +
		"3 orrery/internal/y TestBar SIG-7 assertion closed 1 EPIC-3 - 2026-12-01T08:00:00Z\n" +
		repoB + "\n" +
		"2 pkg/b - exit-2 build set_aside 1 EPIC-2 - 2026-12-01T09:00:00Z\n"
	if got := all.String(); got != wantAll {
		t.Errorf("listing stdout %q, want %q", got, wantAll)
	}

	var one bytes.Buffer
	res = awaitOrrery(t, startOrrery(t, &one, "--socket", daemon, "failures", "--repository", "repo-a"))
	if res.code != exitOK {
		t.Fatalf("listing one repository exit status %d, want %d; stderr %q", res.code, exitOK, res.stderr)
	}
	wantOne := "1 orrery/internal/x TestFoo foo_test.go assertion open 2 EPIC-1 fix 2026-12-01T10:00:00Z\n" +
		"3 orrery/internal/y TestBar SIG-7 assertion closed 1 EPIC-3 - 2026-12-01T08:00:00Z\n"
	if got := one.String(); got != wantOne {
		t.Errorf("listing one repository stdout %q, want %q", got, wantOne)
	}

	want := []string{
		`list repository=""`,
		fmt.Sprintf("list repository=%q", repoA),
	}
	if got := fake.received(); !slices.Equal(got, want) {
		t.Errorf("orreryd received %q, want %q", got, want)
	}
}

// TestFailureLedgerReads_CLIShow shows one item with its identity, description, state, words and occurrences, each
// occurrence with its key lines indented under it. A missing or non-numeric item exits 2 with usage and calls nothing,
// and an item orreryd does not hold exits 1 with its refusal.
func TestFailureLedgerReads_CLIShow(t *testing.T) {
	t.Parallel()
	fake := &fakeFailures{
		item: &v1.FailureItem{
			Id: 1, State: "closed", Words: "shipped with the fix",
			Identity: &v1.FailureIdentity{
				Package: "orrery/internal/x", Test: "TestFoo", File: "foo_test.go", Kind: "assertion",
				Description: "assertion failed: want 1, got 2",
			},
		},
		occurrences: []*v1.FailureOccurrence{
			{Id: 5, Epic: "EPIC-0", Source: "gate", Commit: "def456", Created: failureTestTime(8)},
			{
				Id: 7, Epic: "EPIC-1", Source: "gate", Commit: "abc123", Ruling: "fix", Created: failureTestTime(9),
				KeyLines: "foo_test.go:12: want 1, got 2\nfoo_test.go:13: want 3, got 4\n",
			},
		},
	}
	daemon := serveFailures(t, fake)

	var stdout bytes.Buffer
	res := awaitOrrery(t, startOrrery(t, &stdout, "--socket", daemon, "failures", "show", "1"))
	if res.code != exitOK {
		t.Fatalf("show exit status %d, want %d; stderr %q", res.code, exitOK, res.stderr)
	}
	want := "item 1\n" +
		"state closed\n" +
		"words shipped with the fix\n" +
		"package orrery/internal/x\n" +
		"test TestFoo\n" +
		"file foo_test.go\n" +
		"sign -\n" +
		"kind assertion\n" +
		"description assertion failed: want 1, got 2\n" +
		"occurrences 2\n" +
		"occurrence 5 epic=EPIC-0 source=gate commit=def456 ruling=- time=2026-12-01T08:00:00Z\n" +
		"occurrence 7 epic=EPIC-1 source=gate commit=abc123 ruling=fix time=2026-12-01T09:00:00Z\n" +
		"  foo_test.go:12: want 1, got 2\n" +
		"  foo_test.go:13: want 3, got 4\n"
	if got := stdout.String(); got != want {
		t.Errorf("show stdout %q, want %q", got, want)
	}

	for _, args := range [][]string{{"failures", "show"}, {"failures", "show", "one"}, {"failures", "show", "1", "2"}} {
		bad := awaitOrrery(t, startOrrery(t, &bytes.Buffer{}, append([]string{"--socket", daemon}, args...)...))
		if bad.code != exitUsage {
			t.Errorf("%q exit status %d, want %d; stderr %q", args, bad.code, exitUsage, bad.stderr)
		}
		if !strings.Contains(bad.stderr, "usage: orrery") {
			t.Errorf("%q stderr %q does not print the usage", args, bad.stderr)
		}
	}

	res = awaitOrrery(t, startOrrery(t, &bytes.Buffer{}, "--socket", daemon, "failures", "show", "9"))
	if res.code != exitFailure {
		t.Errorf("show of a missing item exit status %d, want %d; stderr %q", res.code, exitFailure, res.stderr)
	}
	if !strings.Contains(res.stderr, "orrery failures show: ") || !strings.Contains(res.stderr, fakeFailureMissing) {
		t.Errorf("show of a missing item stderr %q, want the refusal", res.stderr)
	}

	wantCalls := []string{"get item=1", "get item=9"}
	if got := fake.received(); !slices.Equal(got, wantCalls) {
		t.Errorf("orreryd received %q, want %q", got, wantCalls)
	}
}

// TestFailureLedgerRecordsAndJoins_CLIReopenSendsWords reopens an item with the words given, joined by spaces, and
// prints the state orreryd answers. Reopen without words, or with a non-numeric item, exits 2 with usage and calls
// nothing. An item orreryd does not hold exits 1 with its refusal.
func TestFailureLedgerRecordsAndJoins_CLIReopenSendsWords(t *testing.T) {
	t.Parallel()
	fake := &fakeFailures{
		item:     &v1.FailureItem{Id: 4, State: "closed"},
		reopened: &v1.FailureItem{Id: 4, State: "open", Words: "the fix did not land"},
	}
	daemon := serveFailures(t, fake)

	var stdout bytes.Buffer
	res := awaitOrrery(t, startOrrery(t, &stdout, "--socket", daemon,
		"failures", "reopen", "4", "the", "fix", "did", "not", "land"))
	if res.code != exitOK {
		t.Fatalf("reopen exit status %d, want %d; stderr %q", res.code, exitOK, res.stderr)
	}
	if got, want := stdout.String(), "open\n"; got != want {
		t.Errorf("reopen stdout %q, want %q", got, want)
	}

	for _, args := range [][]string{
		{"failures", "reopen"},
		{"failures", "reopen", "4"},
		{"failures", "reopen", "4", ""},
		{"failures", "reopen", "four", "the", "fix"},
	} {
		bad := awaitOrrery(t, startOrrery(t, &bytes.Buffer{}, append([]string{"--socket", daemon}, args...)...))
		if bad.code != exitUsage {
			t.Errorf("%q exit status %d, want %d; stderr %q", args, bad.code, exitUsage, bad.stderr)
		}
		if !strings.Contains(bad.stderr, "usage: orrery") {
			t.Errorf("%q stderr %q does not print the usage", args, bad.stderr)
		}
	}

	res = awaitOrrery(t, startOrrery(t, &bytes.Buffer{}, "--socket", daemon, "failures", "reopen", "9", "words"))
	if res.code != exitFailure {
		t.Errorf("reopen of a missing item exit status %d, want %d; stderr %q", res.code, exitFailure, res.stderr)
	}
	if !strings.Contains(res.stderr, "orrery failures reopen: ") || !strings.Contains(res.stderr, fakeFailureMissing) {
		t.Errorf("reopen of a missing item stderr %q, want the refusal", res.stderr)
	}

	want := []string{
		`reopen item=4 words="the fix did not land"`,
		`reopen item=9 words="words"`,
	}
	if got := fake.received(); !slices.Equal(got, want) {
		t.Errorf("orreryd received %q, want %q", got, want)
	}
}

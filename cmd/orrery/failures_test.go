package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// fakeFailureMissing is the message the fake Failures service refuses an item it does not hold with.
const fakeFailureMissing = "fake failures has no such item"

// fakeFailures is an in-process Failures service for the failures tests. It answers ListFailures with the items of the
// repository the call names, or with all of them when it names none; GetFailure with item and its occurrences; and
// SetFailure with set, or with setErr when that is set. A call for an item other than item is refused as not found.
// Each call is recorded as text, and each SetFailure request is kept as it was sent.
type fakeFailures struct {
	items       []*v1.FailureItem
	item        *v1.FailureItem
	occurrences []*v1.FailureOccurrence
	set         *v1.FailureItem
	setErr      error

	mu    sync.Mutex
	calls []string
	sets  []*v1.SetFailureRequest
}

// received returns the calls the fake has received, in order.
func (f *fakeFailures) received() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

// setRequests returns the SetFailure requests the fake has received, in order.
func (f *fakeFailures) setRequests() []*v1.SetFailureRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*v1.SetFailureRequest(nil), f.sets...)
}

// record appends call to the calls the fake has received.
func (f *fakeFailures) record(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
}

// SetFailure implements enginev1connect.FailuresHandler.
func (f *fakeFailures) SetFailure(
	_ context.Context,
	req *connect.Request[v1.SetFailureRequest],
) (*connect.Response[v1.SetFailureResponse], error) {
	f.record(fmt.Sprintf("set item=%d state=%q words=%q", req.Msg.GetItem(), req.Msg.GetState(), req.Msg.GetWords()))
	f.mu.Lock()
	f.sets = append(f.sets, req.Msg)
	f.mu.Unlock()
	if req.Msg.GetItem() != f.item.GetId() {
		return nil, connect.NewError(connect.CodeNotFound, errors.New(fakeFailureMissing))
	}
	if f.setErr != nil {
		return nil, f.setErr
	}
	return connect.NewResponse(&v1.SetFailureResponse{Item: f.set}), nil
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

// serveFailures serves fake as Failures on the session socket beside a daemon socket in a temporary directory. It
// returns the daemon socket path that `--socket` names. The server is closed at cleanup.
func serveFailures(t *testing.T, fake enginev1connect.FailuresHandler) string {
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

// TestFailureLedgerRecordsAndJoins_CLISetSendsWords sets an item to a state with the words given, joined by spaces, and
// prints the state, fixing epic and maker orreryd answers. A set without words, with a blank or missing state, or with
// a non-numeric item exits 2 with usage and calls nothing. An item orreryd does not hold exits 1 with its refusal.
func TestFailureLedgerRecordsAndJoins_CLISetSendsWords(t *testing.T) {
	t.Parallel()
	fake := &fakeFailures{
		item: &v1.FailureItem{Id: 4, State: "closed"},
		set: &v1.FailureItem{
			Id: 4, State: "open", Words: "the fix did not land", Maker: &v1.FailureMaker{Kind: "owner_serve"},
		},
	}
	daemon := serveFailures(t, fake)

	var stdout bytes.Buffer
	res := awaitOrrery(t, startOrrery(t, &stdout, "--socket", daemon,
		"failures", "set", "4", "open", "the", "fix", "did", "not", "land"))
	if res.code != exitOK {
		t.Fatalf("set exit status %d, want %d; stderr %q", res.code, exitOK, res.stderr)
	}
	if got, want := stdout.String(), "state open\nfixing epic -\nmaker owner_serve\n"; got != want {
		t.Errorf("set stdout %q, want %q", got, want)
	}

	for _, args := range [][]string{
		{"failures", "set"},
		{"failures", "set", "4"},
		{"failures", "set", "4", "open"},
		{"failures", "set", "4", "open", ""},
		{"failures", "set", "four", "open", "the", "fix"},
	} {
		bad := awaitOrrery(t, startOrrery(t, &bytes.Buffer{}, append([]string{"--socket", daemon}, args...)...))
		if bad.code != exitUsage {
			t.Errorf("%q exit status %d, want %d; stderr %q", args, bad.code, exitUsage, bad.stderr)
		}
		if !strings.Contains(bad.stderr, "usage: orrery") {
			t.Errorf("%q stderr %q does not print the usage", args, bad.stderr)
		}
	}

	res = awaitOrrery(t, startOrrery(t, &bytes.Buffer{}, "--socket", daemon, "failures", "set", "9", "closed", "words"))
	if res.code != exitFailure {
		t.Errorf("set of a missing item exit status %d, want %d; stderr %q", res.code, exitFailure, res.stderr)
	}
	if !strings.Contains(res.stderr, "orrery failures set: ") || !strings.Contains(res.stderr, fakeFailureMissing) {
		t.Errorf("set of a missing item stderr %q, want the refusal", res.stderr)
	}

	want := []string{
		`set item=4 state="open" words="the fix did not land"`,
		`set item=9 state="closed" words="words"`,
	}
	if got := fake.received(); !slices.Equal(got, want) {
		t.Errorf("orreryd received %q, want %q", got, want)
	}
}

// setFailureCLI runs `orrery failures set` with args against the daemon socket daemon, and returns the command's result
// and its stdout.
func setFailureCLI(t *testing.T, daemon string, args ...string) (runResult, string) {
	t.Helper()
	var stdout bytes.Buffer
	res := awaitOrrery(t, startOrrery(t, &stdout, append([]string{"--socket", daemon, "failures", "set"}, args...)...))
	return res, stdout.String()
}

// TestFailuresSetFailureState_SendsEachState checks that `orrery failures set` sends the item, the state and the words
// for each of the four states, with the owner_serve maker when no maker flag is given and no epic.
func TestFailuresSetFailureState_SendsEachState(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"open", "fixing", "closed", "set_aside"} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			fake := &fakeFailures{
				item: &v1.FailureItem{Id: 4},
				set:  &v1.FailureItem{Id: 4, State: state, Maker: &v1.FailureMaker{Kind: "owner_serve"}},
			}
			daemon := serveFailures(t, fake)

			res, stdout := setFailureCLI(t, daemon, "4", state, "the", "owner's", "words")

			if res.code != exitOK {
				t.Fatalf("set %s exit status %d, want %d; stderr %q", state, res.code, exitOK, res.stderr)
			}
			if want := "state " + state + "\nfixing epic -\nmaker owner_serve\n"; stdout != want {
				t.Errorf("set %s stdout %q, want %q", state, stdout, want)
			}
			want := &v1.SetFailureRequest{
				Item: 4, State: state, Words: "the owner's words", Maker: &v1.FailureMaker{Kind: "owner_serve"},
			}
			if got := fake.setRequests(); len(got) != 1 || !proto.Equal(got[0], want) {
				t.Errorf("SetFailure requests %v, want %v", got, want)
			}
		})
	}
}

// TestFailuresSetFailureState_SendsMakerAndEpic checks that the flags of `orrery failures set` make the maker each
// kind takes, and that --epic names the epic fixing the item.
func TestFailuresSetFailureState_SendsMakerAndEpic(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		args []string
		want *v1.SetFailureRequest
	}{
		{
			name: "owner_serve with an epic",
			args: []string{"--epic", "orrery/fix", "4", "fixing", "the", "fix"},
			want: &v1.SetFailureRequest{
				Item: 4, State: "fixing", Words: "the fix", Epic: "orrery/fix",
				Maker: &v1.FailureMaker{Kind: "owner_serve"},
			},
		},
		{
			name: "owner_conversation with the owner's quote",
			args: []string{"--quote", "Close it.", "4", "closed", "gate", "is", "green"},
			want: &v1.SetFailureRequest{
				Item: 4, State: "closed", Words: "gate is green",
				Maker: &v1.FailureMaker{Kind: "owner_conversation", Quote: "Close it."},
			},
		},
		{
			name: "conversation with its reason, design and delegation",
			args: []string{
				"--reason", "The gate reports it on every run.", "--design", "synthetic-design", "--delegation", "3",
				"4", "set_aside", "Set", "aside.",
			},
			want: &v1.SetFailureRequest{
				Item: 4, State: "set_aside", Words: "Set aside.",
				Maker: &v1.FailureMaker{
					Kind: "conversation", Reason: "The gate reports it on every run.", Design: "synthetic-design",
					Delegation: 3,
				},
			},
		},
		{
			name: "conversation with a reason alone",
			args: []string{"--reason", "The gate is flaky.", "4", "closed", "Closed."},
			want: &v1.SetFailureRequest{
				Item: 4, State: "closed", Words: "Closed.",
				Maker: &v1.FailureMaker{Kind: "conversation", Reason: "The gate is flaky."},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeFailures{item: &v1.FailureItem{Id: 4}, set: &v1.FailureItem{Id: 4}}
			daemon := serveFailures(t, fake)

			res, _ := setFailureCLI(t, daemon, tc.args...)

			if res.code != exitOK {
				t.Fatalf("set exit status %d, want %d; stderr %q", res.code, exitOK, res.stderr)
			}
			if got := fake.setRequests(); len(got) != 1 || !proto.Equal(got[0], tc.want) {
				t.Errorf("SetFailure requests %v, want %v", got, tc.want)
			}
		})
	}
}

// TestFailuresSetFailureState_PrintsStateFixingEpicAndMaker checks that `orrery failures set` prints the state, the
// fixing epic and the maker orreryd answers, one labeled line each.
func TestFailuresSetFailureState_PrintsStateFixingEpicAndMaker(t *testing.T) {
	t.Parallel()
	fake := &fakeFailures{
		item: &v1.FailureItem{Id: 4},
		set: &v1.FailureItem{
			Id: 4, State: "fixing", FixingEpic: "orrery/fix", Maker: &v1.FailureMaker{Kind: "conversation"},
		},
	}
	daemon := serveFailures(t, fake)

	res, stdout := setFailureCLI(t, daemon, "--reason", "The owner asked.", "4", "fixing", "the", "fix")

	if res.code != exitOK {
		t.Fatalf("set exit status %d, want %d; stderr %q", res.code, exitOK, res.stderr)
	}
	if want := "state fixing\nfixing epic orrery/fix\nmaker conversation\n"; stdout != want {
		t.Errorf("set stdout %q, want %q", stdout, want)
	}
}

// TestFailuresSetFailureState_RefusesUsage checks that `orrery failures set` exits 2 with usage, and calls nothing, for
// blank or missing words, a blank or missing state, a non-numeric item, flags that do not fit together, and an unknown
// flag.
func TestFailuresSetFailureState_RefusesUsage(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		args []string
	}{
		{"blank words", []string{"4", "closed", ""}},
		{"space-only words", []string{"4", "closed", " ", "\t"}},
		{"missing state", []string{"4"}},
		{"missing words", []string{"4", "closed"}},
		{"blank state", []string{"4", "", "words"}},
		{"non-numeric item", []string{"four", "closed", "words"}},
		{"quote with reason", []string{"--quote", "Close it.", "--reason", "Flaky.", "4", "closed", "words"}},
		{"design without reason", []string{"--design", "synthetic-design", "4", "closed", "words"}},
		{"delegation without reason", []string{"--delegation", "3", "4", "closed", "words"}},
		{"unknown flag", []string{"--bogus", "4", "closed", "words"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeFailures{item: &v1.FailureItem{Id: 4}, set: &v1.FailureItem{Id: 4}}
			daemon := serveFailures(t, fake)

			res, _ := setFailureCLI(t, daemon, tc.args...)

			if res.code != exitUsage {
				t.Errorf("set %q exit status %d, want %d; stderr %q", tc.args, res.code, exitUsage, res.stderr)
			}
			if !strings.Contains(res.stderr, "usage: orrery") {
				t.Errorf("set %q stderr %q does not print the usage", tc.args, res.stderr)
			}
			if got := fake.received(); len(got) != 0 {
				t.Errorf("set %q reached orreryd with %q, want no call", tc.args, got)
			}
		})
	}
}

// TestFailuresSetFailureState_PassesRefusalsThrough checks that a refusal orreryd makes of `orrery failures set` is
// written to stderr with exit 1: an item it does not hold, a state it does not take, and a delegation the design does
// not hold.
func TestFailuresSetFailureState_PassesRefusalsThrough(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		setErr error
		args   []string
		want   string
	}{
		{
			name: "an item orreryd does not hold",
			args: []string{"9", "closed", "words"},
			want: fakeFailureMissing,
		},
		{
			name: "a state orreryd does not take",
			setErr: connect.NewError(connect.CodeInvalidArgument,
				errors.New(`state: "bogus" is not open, fixing, closed or set_aside`)),
			args: []string{"4", "bogus", "words"},
			want: `state: "bogus" is not open, fixing, closed or set_aside`,
		},
		{
			name: "a delegation the design does not hold",
			setErr: connect.NewError(connect.CodeFailedPrecondition,
				errors.New("maker: design synthetic-design holds no delegation 9")),
			args: []string{
				"--reason", "Flaky.", "--design", "synthetic-design", "--delegation", "9", "4", "set_aside", "w",
			},
			want: "maker: design synthetic-design holds no delegation 9",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeFailures{item: &v1.FailureItem{Id: 4}, set: &v1.FailureItem{Id: 4}, setErr: tc.setErr}
			daemon := serveFailures(t, fake)

			res, stdout := setFailureCLI(t, daemon, tc.args...)

			if res.code != exitFailure {
				t.Errorf("set exit status %d, want %d; stderr %q", res.code, exitFailure, res.stderr)
			}
			if !strings.Contains(res.stderr, "orrery failures set: ") || !strings.Contains(res.stderr, tc.want) {
				t.Errorf("set stderr %q, want the refusal %q", res.stderr, tc.want)
			}
			if stdout != "" {
				t.Errorf("set of a refused call wrote %q to stdout, want nothing", stdout)
			}
		})
	}
}

// TestFailuresSetFailureState_ShowPrintsMaker checks that `orrery failures show` prints the fixing epic and the maker
// an item was moved with: its kind, its reason, design, delegation and the delegation's words.
func TestFailuresSetFailureState_ShowPrintsMaker(t *testing.T) {
	t.Parallel()
	fake := &fakeFailures{
		item: &v1.FailureItem{
			Id: 1, State: "fixing", Words: "Fixing in the tip.", FixingEpic: "orrery/fix",
			Identity: &v1.FailureIdentity{Package: "orrery/internal/x", Kind: "assertion"},
			Maker: &v1.FailureMaker{
				Kind: "conversation", Reason: "The owner asked.", Design: "synthetic-design", Delegation: 3,
				DelegationWords: "Fix what the gate keeps reporting.",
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
		"state fixing\n" +
		"words Fixing in the tip.\n" +
		"fixing epic orrery/fix\n" +
		"maker conversation\n" +
		"reason The owner asked.\n" +
		"design synthetic-design\n" +
		"delegation 3\n" +
		"delegation words Fix what the gate keeps reporting.\n" +
		"package orrery/internal/x\n" +
		"test -\n" +
		"file -\n" +
		"sign -\n" +
		"kind assertion\n" +
		"description -\n" +
		"occurrences 0\n"
	if got := stdout.String(); got != want {
		t.Errorf("show stdout %q, want %q", got, want)
	}
}

// callerFailures is the Failures service behind the caller tests. SetFailure records the request headers of each call
// and answers with the item the request names, in the state and with the maker it gives. The other methods are not
// reached by these tests.
type callerFailures struct {
	enginev1connect.UnimplementedFailuresHandler
	mu     sync.Mutex
	header http.Header
}

// SetFailure implements enginev1connect.FailuresHandler.
func (f *callerFailures) SetFailure(
	_ context.Context,
	req *connect.Request[v1.SetFailureRequest],
) (*connect.Response[v1.SetFailureResponse], error) {
	f.mu.Lock()
	f.header = req.Header().Clone()
	f.mu.Unlock()
	item := &v1.FailureItem{Id: req.Msg.GetItem(), State: req.Msg.GetState(), Maker: req.Msg.GetMaker()}
	return connect.NewResponse(&v1.SetFailureResponse{Item: item}), nil
}

// lastHeader returns the request headers of the most recent SetFailure call, or nil when there was none.
func (f *callerFailures) lastHeader() http.Header {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.header
}

// assertNoCallerHeader checks that header carries none of the headers that name the caller's session.
func assertNoCallerHeader(t *testing.T, header http.Header) {
	t.Helper()
	for _, name := range []string{protocol.HeaderSession, protocol.HeaderTmux, protocol.HeaderTmuxPane} {
		if got := header.Get(name); got != "" {
			t.Errorf("%s = %q, want no caller header", name, got)
		}
	}
}

// runCallerSetFailure serves fake as Failures and runs `orrery --socket S failures set 4 open the words` with getenv
// as its environment. It checks that the command exits 0, and returns the request headers of the SetFailure call.
func runCallerSetFailure(t *testing.T, fake *callerFailures, getenv func(string) string) http.Header {
	t.Helper()
	daemon := serveFailures(t, fake)
	stdin, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatalf("open %s: %v", os.DevNull, err)
	}
	t.Cleanup(func() { closeFile(t, stdin) })
	var stdout, stderr bytes.Buffer
	args := []string{"--socket", daemon, "failures", "set", "4", "open", "the", "words"}
	if code := run(args, stdin, &stdout, &stderr, getenv); code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr %q", code, stderr.String())
	}
	header := fake.lastHeader()
	if header == nil {
		t.Fatal("failures service received no SetFailure call")
	}
	return header
}

// TestFailuresSetFailureState_SendsSessionHeader runs `orrery failures set` in a session that orrery started and checks
// that the Failures service receives the session as Orrery-Session on SetFailure.
func TestFailuresSetFailureState_SendsSessionHeader(t *testing.T) {
	t.Parallel()
	getenv := envFrom(map[string]string{protocol.EnvSession: "session-9"})
	header := runCallerSetFailure(t, &callerFailures{}, getenv)
	if got := header.Get(protocol.HeaderSession); got != "session-9" {
		t.Fatalf("%s = %q, want %q", protocol.HeaderSession, got, "session-9")
	}
}

// TestFailuresSetFailureState_NoSessionSendsNoCallerHeader runs `orrery failures set` with no session in its
// environment and checks that the Failures service receives no caller header on SetFailure.
func TestFailuresSetFailureState_NoSessionSendsNoCallerHeader(t *testing.T) {
	t.Parallel()
	header := runCallerSetFailure(t, &callerFailures{}, envFrom(nil))
	assertNoCallerHeader(t, header)
}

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

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// fakeUpkeep is an in-process Upkeep service for the upkeep tests. It answers GrantUpkeep with grant, RevokeUpkeep with
// revoke and ListUpkeep with list. When refusal is set, a grant or a revoke whose call carries a session header is
// refused as permission denied with it, as orreryd refuses a session's call. Each grant and revoke is recorded as text.
type fakeUpkeep struct {
	grant    *v1.GrantUpkeepResponse
	revoke   *v1.RevokeUpkeepResponse
	list     *v1.ListUpkeepResponse
	refusal  string
	mu       sync.Mutex
	recorded []string
}

// refuses returns the refusal a grant or a revoke carrying header gets, or nil when the fake takes the call.
func (f *fakeUpkeep) refuses(header http.Header) error {
	if f.refusal == "" || header.Get(protocol.HeaderSession) == "" {
		return nil
	}
	return connect.NewError(connect.CodePermissionDenied, errors.New(f.refusal))
}

// received returns the calls the fake has received, in order.
func (f *fakeUpkeep) received() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.recorded...)
}

// record appends call to the calls the fake has received.
func (f *fakeUpkeep) record(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.recorded = append(f.recorded, call)
}

// GrantUpkeep implements enginev1connect.UpkeepHandler.
func (f *fakeUpkeep) GrantUpkeep(
	_ context.Context,
	req *connect.Request[v1.GrantUpkeepRequest],
) (*connect.Response[v1.GrantUpkeepResponse], error) {
	f.record(fmt.Sprintf("grant repository=%q words=%q", req.Msg.GetRepository(), req.Msg.GetWords()))
	if err := f.refuses(req.Header()); err != nil {
		return nil, err
	}
	return connect.NewResponse(f.grant), nil
}

// RevokeUpkeep implements enginev1connect.UpkeepHandler.
func (f *fakeUpkeep) RevokeUpkeep(
	_ context.Context,
	req *connect.Request[v1.RevokeUpkeepRequest],
) (*connect.Response[v1.RevokeUpkeepResponse], error) {
	f.record(fmt.Sprintf("revoke repository=%q words=%q", req.Msg.GetRepository(), req.Msg.GetWords()))
	if err := f.refuses(req.Header()); err != nil {
		return nil, err
	}
	return connect.NewResponse(f.revoke), nil
}

// ListUpkeep implements enginev1connect.UpkeepHandler.
func (f *fakeUpkeep) ListUpkeep(
	_ context.Context,
	_ *connect.Request[v1.ListUpkeepRequest],
) (*connect.Response[v1.ListUpkeepResponse], error) {
	return connect.NewResponse(f.list), nil
}

// serveUpkeep serves fake as Upkeep on the session socket beside a daemon socket in a temporary directory. It returns
// the daemon socket path that `--socket` names. The server is closed at cleanup.
func serveUpkeep(t *testing.T, fake *fakeUpkeep) string {
	t.Helper()
	daemon := filepath.Join(t.TempDir(), "orreryd.sock")
	ln, err := net.Listen("unix", protocol.SessionSocketPath(daemon))
	if err != nil {
		t.Fatalf("listen on the session socket: %v", err)
	}
	mux := http.NewServeMux()
	path, handler := enginev1connect.NewUpkeepHandler(fake)
	mux.Handle(path, handler)
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		if err := srv.Close(); err != nil {
			t.Errorf("close upkeep server: %v", err)
		}
	})
	return daemon
}

// upkeepFixtureListing returns the authorizations the listing test's fake holds, newest first: a live one for repoA
// with one epic still in build, and a revoked one for repoB whose epic has settled.
func upkeepFixtureListing(repoA, repoB string) []*v1.UpkeepAuthorization {
	return []*v1.UpkeepAuthorization{
		{
			Id: 2, Repository: repoA, Words: "fix the ledger", Granted: failureTestTime(10),
			Epics: []*v1.UpkeepEpic{
				{Epic: "EPIC-1", Phase: "build", Items: []int64{1, 3}, Created: failureTestTime(10)},
			},
		},
		{
			Id: 1, Repository: repoB, Words: "earlier words", Granted: failureTestTime(9),
			Revoked: failureTestTime(11), RevokeWords: "stop",
			Epics: []*v1.UpkeepEpic{
				{
					Epic: "EPIC-0", Phase: "released", Items: []int64{2}, Created: failureTestTime(9),
					Settled: failureTestTime(10), SettledPhase: "released",
				},
			},
		},
	}
}

// TestUpkeepAuthorizationCLI_GrantRevokeList grants, revokes and lists upkeep through the session socket. A grant and a
// revoke send the repository made absolute and the words joined, and print the reply orreryd gives. The listing prints
// each authorization with its state, repository, grant and words, and its epics with their phases. A wrong form exits 2
// and calls nothing.
func TestUpkeepAuthorizationCLI_GrantRevokeList(t *testing.T) {
	t.Parallel()
	repoA, err := filepath.Abs("repo-a")
	if err != nil {
		t.Fatalf("absolute path of repo-a: %v", err)
	}
	repoB, err := filepath.Abs("repo-b")
	if err != nil {
		t.Fatalf("absolute path of repo-b: %v", err)
	}
	fixtures := upkeepFixtureListing(repoA, repoB)
	fake := &fakeUpkeep{
		grant: &v1.GrantUpkeepResponse{
			Authorization: fixtures[0],
			Reply:         "upkeep granted for " + repoA,
		},
		revoke: &v1.RevokeUpkeepResponse{
			Authorization: fixtures[0],
			LiveEpics:     []string{"EPIC-1"},
			Reply:         "upkeep revoked for " + repoA + ". Live upkeep epics: EPIC-1.",
		},
		list: &v1.ListUpkeepResponse{Authorizations: fixtures},
	}
	daemon := serveUpkeep(t, fake)

	var grantOut bytes.Buffer
	res := awaitOrrery(t, startOrrery(t, &grantOut, "--socket", daemon,
		"upkeep", "grant", "repo-a", "fix", "the", "ledger"))
	if res.code != exitOK {
		t.Fatalf("grant exit status %d, want %d; stderr %q", res.code, exitOK, res.stderr)
	}
	if got, want := grantOut.String(), "upkeep granted for "+repoA+"\n"; got != want {
		t.Errorf("grant stdout %q, want %q", got, want)
	}

	var revokeOut bytes.Buffer
	res = awaitOrrery(t, startOrrery(t, &revokeOut, "--socket", daemon,
		"upkeep", "revoke", "repo-a", "stop", "now"))
	if res.code != exitOK {
		t.Fatalf("revoke exit status %d, want %d; stderr %q", res.code, exitOK, res.stderr)
	}
	wantRevoke := "upkeep revoked for " + repoA + ". Live upkeep epics: EPIC-1.\n"
	if got := revokeOut.String(); got != wantRevoke {
		t.Errorf("revoke stdout %q, want %q", got, wantRevoke)
	}

	var listOut bytes.Buffer
	res = awaitOrrery(t, startOrrery(t, &listOut, "--socket", daemon, "upkeep"))
	if res.code != exitOK {
		t.Fatalf("listing exit status %d, want %d; stderr %q", res.code, exitOK, res.stderr)
	}
	wantList := "authorization 2 live repository=" + repoA + " granted=2026-12-01T10:00:00Z words=\"fix the ledger\"\n" +
		"  epic EPIC-1 phase=build items=1,3 created=2026-12-01T10:00:00Z settled=- settled_phase=-\n" +
		"authorization 1 revoked repository=" + repoB + " granted=2026-12-01T09:00:00Z words=\"earlier words\"" +
		" revoked=2026-12-01T11:00:00Z revoke_words=\"stop\"\n" +
		"  epic EPIC-0 phase=released items=2 created=2026-12-01T09:00:00Z settled=2026-12-01T10:00:00Z" +
		" settled_phase=released\n"
	if got := listOut.String(); got != wantList {
		t.Errorf("listing stdout %q, want %q", got, wantList)
	}

	for _, args := range [][]string{
		{"upkeep", "grant"},
		{"upkeep", "grant", "repo-a"},
		{"upkeep", "grant", "", "fix"},
		{"upkeep", "revoke", "repo-a", "  "},
		{"upkeep", "sync"},
	} {
		bad := awaitOrrery(t, startOrrery(t, &bytes.Buffer{}, append([]string{"--socket", daemon}, args...)...))
		if bad.code != exitUsage {
			t.Errorf("%q exit status %d, want %d; stderr %q", args, bad.code, exitUsage, bad.stderr)
		}
		if !strings.Contains(bad.stderr, "usage: orrery") {
			t.Errorf("%q stderr %q does not print the usage", args, bad.stderr)
		}
	}

	want := []string{
		fmt.Sprintf("grant repository=%q words=%q", repoA, "fix the ledger"),
		fmt.Sprintf("revoke repository=%q words=%q", repoA, "stop now"),
	}
	if got := fake.received(); !slices.Equal(got, want) {
		t.Errorf("orreryd received %q, want %q", got, want)
	}
}

// TestUpkeepAuthorizationCLI_RefusalExits1 runs a grant and a revoke from a session, whose caller header the command
// sends. orreryd refuses each as permission denied, and the command writes the refusal's reason to stderr and exits 1,
// with nothing on stdout.
func TestUpkeepAuthorizationCLI_RefusalExits1(t *testing.T) {
	const reason = "the owner grants and revokes upkeep authorization; run orrery upkeep from your own terminal"
	t.Setenv(protocol.EnvSession, "session-1")
	fake := &fakeUpkeep{refusal: reason}
	daemon := serveUpkeep(t, fake)

	for _, verb := range [][]string{
		{"upkeep", "grant", "repo-a", "fix", "the", "ledger"},
		{"upkeep", "revoke", "repo-a", "stop"},
	} {
		var stdout bytes.Buffer
		res := awaitOrrery(t, startOrrery(t, &stdout, append([]string{"--socket", daemon}, verb...)...))
		if res.code != exitFailure {
			t.Errorf("%q exit status %d, want %d; stderr %q", verb, res.code, exitFailure, res.stderr)
		}
		if !strings.Contains(res.stderr, "orrery "+verb[0]+" "+verb[1]+": ") || !strings.Contains(res.stderr, reason) {
			t.Errorf("%q stderr %q, want the refusal and its reason", verb, res.stderr)
		}
		if stdout.Len() != 0 {
			t.Errorf("%q stdout %q, want none for a refusal", verb, stdout.String())
		}
	}
}

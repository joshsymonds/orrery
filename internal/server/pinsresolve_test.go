package server_test

import (
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// The directories and the serving user's home the Pins.Resolve tests name. They are invented. The home is set as $HOME,
// which Resolve reads for the parents it answers.
const (
	pinsResolveHome      = "/home/ada"
	pinsResolveWork      = "/home/ada/Work"
	pinsResolveGlobex    = "/home/ada/Work/globex"
	pinsResolveAPI       = "/home/ada/Work/globex/api"
	pinsResolveAcme      = "/home/ada/Work/acme"
	pinsResolveAcmeApp   = "/home/ada/Work/acme/app"
	pinsResolveWorkspace = "/home/ada/Work/globex/ws"
	pinsResolveWorkshp   = "/home/ada/Workshop"
	pinsResolveRun       = "/home/ada/Workshop/run"
	pinsResolveNotes     = "/home/ada/Personal/notes"
	pinsResolveOutside   = "/srv/shared/repo"
)

// pinsResolveAccounts holds the ids of the accounts the Resolve tests use: alpha is pinned to /home/ada/Work, beta to
// /home/ada/Work/globex, and gamma is the default.
type pinsResolveAccounts struct {
	alpha, beta, gamma string
}

// newPinsResolveHarness serves a harness with $HOME set to the home the tests name, and adds the three accounts. It is
// not parallel, because it sets $HOME.
func newPinsResolveHarness(t *testing.T) (pinsTestHarness, pinsResolveAccounts) {
	t.Helper()
	t.Setenv("HOME", pinsResolveHome)
	h := newPinsTestHarness(t)
	return h, pinsResolveAccounts{
		alpha: addPinTestAccount(t, h, "alpha"),
		beta:  addPinTestAccount(t, h, "beta"),
		gamma: addPinTestAccount(t, h, "gamma"),
	}
}

// seedPinsResolvePins pins /home/ada/Work to alpha and /home/ada/Work/globex to beta, and makes gamma the default.
func seedPinsResolvePins(t *testing.T, h pinsTestHarness, accounts pinsResolveAccounts) {
	t.Helper()
	for _, pin := range []struct{ dir, account string }{
		{pinsResolveWork, accounts.alpha},
		{pinsResolveGlobex, accounts.beta},
	} {
		if _, err := h.Pins.Put(t.Context(), connect.NewRequest(&orreryv1.PinsPutRequest{
			Dir: pin.dir, Account: pin.account,
		})); err != nil {
			t.Fatalf("Put %s: %v", pin.dir, err)
		}
	}
	if _, err := h.Accounts.SetDefault(t.Context(), connect.NewRequest(&orreryv1.AccountsSetDefaultRequest{
		Account: accounts.gamma,
	})); err != nil {
		t.Fatalf("SetDefault: %v", err)
	}
}

// applyPinsResolveOp stores op through h's store, dated at the engine clock, and fails t unless it is stored.
func applyPinsResolveOp(t *testing.T, h pinsTestHarness, op store.EngineOp) {
	t.Helper()
	if err := h.Store.ApplyEngine(t.Context(), []store.EngineOp{op}, time.Unix(accountsEngineTime, 0)); err != nil {
		t.Fatalf("store engine op: %v", err)
	}
}

// seedPinsResolveConversations stores three conversations and a step on pinsTestHost: a pane in /home/ada/Work/acme/app,
// a headless session in /home/ada/Workshop/run, a headless session in /home/ada/Work/globex/api, and a step whose
// workspace is /home/ada/Work/globex/ws.
func seedPinsResolveConversations(t *testing.T, h pinsTestHarness) {
	t.Helper()
	pane := store.Pane{
		Host: pinsTestHost, ID: "a-pane", Pane: "%1", Fields: store.Fields{Dir: pinsResolveAcmeApp},
	}
	if err := h.Store.SyncPane(t.Context(), "pinsresolve", pane, time.Unix(accountsEngineTime, 0)); err != nil {
		t.Fatalf("SyncPane: %v", err)
	}
	addPinTestSession(t, h, store.EngineAdd{
		ID: "b-headless", Dir: pinsResolveRun, State: "waiting", Host: pinsTestHost,
	})
	addPinTestSession(t, h, store.EngineAdd{
		ID: "c-headless", Dir: pinsResolveAPI, State: "waiting", Host: pinsTestHost,
	})
	applyPinsResolveOp(t, h, store.StepAdd{
		ID: "s-step", Agent: "implementer", Prompt: "p", Schema: "{}", Workspace: pinsResolveWorkspace,
		Revision: "r", Worktree: "/wt/s-step", DoneValue: "done", Host: pinsTestHost,
	})
}

// seedPinsResolveOtherHost stores a headless session, a pane, and a step on another host, each in a directory under
// /home/ada/Workshop, which the default holds.
func seedPinsResolveOtherHost(t *testing.T, h pinsTestHarness) {
	t.Helper()
	addPinTestSession(t, h, store.EngineAdd{
		ID: "d-other", Dir: "/home/ada/Workshop/elsewhere", State: "waiting", Host: "other-host",
	})
	pane := store.Pane{
		Host: "other-host", ID: "z-other", Pane: "%9", Fields: store.Fields{Dir: "/home/ada/Workshop/pane-elsewhere"},
	}
	if err := h.Store.SyncPane(t.Context(), "pinsresolve", pane, time.Unix(accountsEngineTime, 0)); err != nil {
		t.Fatalf("SyncPane other host: %v", err)
	}
	applyPinsResolveOp(t, h, store.StepAdd{
		ID: "t-other", Agent: "implementer", Prompt: "p", Schema: "{}", Workspace: "/home/ada/Workshop/other-ws",
		Revision: "r", Worktree: "/wt/t-other", DoneValue: "done", Host: "other-host",
	})
}

// pinsResolveOf asks h's Pins service to resolve req and returns its entries, failing t unless it answers.
func pinsResolveOf(t *testing.T, h pinsTestHarness, req *orreryv1.PinsResolveRequest) []*orreryv1.PinsResolveEntry {
	t.Helper()
	resolved, err := h.Pins.Resolve(t.Context(), connect.NewRequest(req))
	if err != nil {
		t.Fatalf("Resolve %v: %v", req, err)
	}
	return resolved.Msg.GetEntries()
}

// pinsResolveEntry returns the entry a Resolve test expects for dir.
func pinsResolveEntry(dir, account, pin string, pinned bool, moves int64) *orreryv1.PinsResolveEntry {
	return &orreryv1.PinsResolveEntry{Dir: dir, Account: account, Pin: pin, Pinned: pinned, Moves: moves}
}

// assertPinsResolveEntries fails t unless got holds the want entries, in order.
func assertPinsResolveEntries(t *testing.T, got []*orreryv1.PinsResolveEntry, want ...*orreryv1.PinsResolveEntry) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("Resolve answered %d entries, want %d: %v", len(got), len(want), got)
	}
	for i := range want {
		if !proto.Equal(got[i], want[i]) {
			t.Errorf("entry %d = %v, want %v", i, got[i], want[i])
		}
	}
}

func TestPinsResolveAnswersEachDirectoryByItsPin(t *testing.T) {
	h, accounts := newPinsResolveHarness(t)
	seedPinsResolvePins(t, h, accounts)

	tests := []struct {
		name string
		dir  string
		want *orreryv1.PinsResolveEntry
	}{
		{
			"deeper pin holds its directory", pinsResolveAPI,
			pinsResolveEntry(pinsResolveAPI, accounts.beta, pinsResolveGlobex, false, 0),
		},
		{
			"pin above holds a sibling", pinsResolveAcme,
			pinsResolveEntry(pinsResolveAcme, accounts.alpha, pinsResolveWork, false, 0),
		},
		{
			"sibling by prefix only is the default", pinsResolveWorkshp,
			pinsResolveEntry(pinsResolveWorkshp, accounts.gamma, "", false, 0),
		},
		{
			"unrelated directory is the default", pinsResolveNotes,
			pinsResolveEntry(pinsResolveNotes, accounts.gamma, "", false, 0),
		},
		{
			"pin's own directory is pinned", pinsResolveWork,
			pinsResolveEntry(pinsResolveWork, accounts.alpha, pinsResolveWork, true, 0),
		},
		{
			"deeper pin's own directory is pinned", pinsResolveGlobex,
			pinsResolveEntry(pinsResolveGlobex, accounts.beta, pinsResolveGlobex, true, 0),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := pinsResolveOf(t, h, &orreryv1.PinsResolveRequest{Dir: tt.dir})
			assertPinsResolveEntries(t, got, tt.want)
		})
	}
}

func TestPinsResolveParentsAnswerUpToHome(t *testing.T) {
	h, accounts := newPinsResolveHarness(t)
	seedPinsResolvePins(t, h, accounts)
	seedPinsResolveConversations(t, h)

	// Without parents a request answers its directory alone.
	assertPinsResolveEntries(t,
		pinsResolveOf(t, h, &orreryv1.PinsResolveRequest{Dir: pinsResolveAPI}),
		pinsResolveEntry(pinsResolveAPI, accounts.beta, pinsResolveGlobex, false, 1),
	)

	// With parents, each parent comes after dir, nearest first, up to and including home.
	assertPinsResolveEntries(t,
		pinsResolveOf(t, h, &orreryv1.PinsResolveRequest{Dir: pinsResolveAPI, Parents: true}),
		pinsResolveEntry(pinsResolveAPI, accounts.beta, pinsResolveGlobex, false, 1),
		pinsResolveEntry(pinsResolveGlobex, accounts.beta, pinsResolveGlobex, true, 0),
		pinsResolveEntry(pinsResolveWork, accounts.alpha, pinsResolveWork, true, 0),
		pinsResolveEntry(pinsResolveHome, accounts.gamma, "", false, 1),
	)

	// A directory outside home has no parents, and home has none above it.
	assertPinsResolveEntries(t,
		pinsResolveOf(t, h, &orreryv1.PinsResolveRequest{Dir: pinsResolveOutside, Parents: true}),
		pinsResolveEntry(pinsResolveOutside, accounts.gamma, "", false, 0),
	)
	assertPinsResolveEntries(t,
		pinsResolveOf(t, h, &orreryv1.PinsResolveRequest{Dir: pinsResolveHome, Parents: true}),
		pinsResolveEntry(pinsResolveHome, accounts.gamma, "", false, 1),
	)
}

func TestPinsResolveKnownAnswersEveryDirectoryOrreryKnows(t *testing.T) {
	h, accounts := newPinsResolveHarness(t)
	seedPinsResolvePins(t, h, accounts)
	seedPinsResolveConversations(t, h)

	// The directory asked for comes first, then the pane, headless and step directories in order, then the pins. A
	// directory the list names twice is answered once, at its first place.
	assertPinsResolveEntries(t,
		pinsResolveOf(t, h, &orreryv1.PinsResolveRequest{Dir: pinsResolveWork, Parents: true, Known: true}),
		pinsResolveEntry(pinsResolveWork, accounts.alpha, pinsResolveWork, true, 0),
		pinsResolveEntry(pinsResolveHome, accounts.gamma, "", false, 1),
		pinsResolveEntry(pinsResolveAcmeApp, accounts.alpha, pinsResolveWork, false, 1),
		pinsResolveEntry(pinsResolveRun, accounts.gamma, "", false, 1),
		pinsResolveEntry(pinsResolveAPI, accounts.beta, pinsResolveGlobex, false, 1),
		pinsResolveEntry(pinsResolveWorkspace, accounts.beta, pinsResolveGlobex, false, 0),
		pinsResolveEntry(pinsResolveGlobex, accounts.beta, pinsResolveGlobex, true, 0),
	)

	assertPinsResolveEntries(t,
		pinsResolveOf(t, h, &orreryv1.PinsResolveRequest{Dir: pinsResolveNotes, Known: true}),
		pinsResolveEntry(pinsResolveNotes, accounts.gamma, "", false, 0),
		pinsResolveEntry(pinsResolveAcmeApp, accounts.alpha, pinsResolveWork, false, 1),
		pinsResolveEntry(pinsResolveRun, accounts.gamma, "", false, 1),
		pinsResolveEntry(pinsResolveAPI, accounts.beta, pinsResolveGlobex, false, 1),
		pinsResolveEntry(pinsResolveWorkspace, accounts.beta, pinsResolveGlobex, false, 0),
		pinsResolveEntry(pinsResolveWork, accounts.alpha, pinsResolveWork, true, 0),
		pinsResolveEntry(pinsResolveGlobex, accounts.beta, pinsResolveGlobex, true, 0),
	)
}

func TestPinsResolveOtherHostSessionNeitherCountedNorOffered(t *testing.T) {
	h, accounts := newPinsResolveHarness(t)
	seedPinsResolvePins(t, h, accounts)
	seedPinsResolveConversations(t, h)
	req := &orreryv1.PinsResolveRequest{Dir: pinsResolveWorkshp, Parents: true, Known: true}
	before := pinsResolveOf(t, h, req)

	// The other host's headless session, pane and step lie under /home/ada/Workshop, which the default holds. Were
	// they this host's, a pin on /home/ada/Workshop would move two conversations and offer their directories.
	seedPinsResolveOtherHost(t, h)
	after := pinsResolveOf(t, h, req)

	assertPinsResolveEntries(t, after, before...)
}

func TestPinsResolveRefusesADirectoryThatIsNotClean(t *testing.T) {
	h, _ := newPinsResolveHarness(t)
	tests := []struct {
		dir     string
		message string
	}{
		{"", `directory "" is not absolute`},
		{"home/ada/Work", `directory "home/ada/Work" is not absolute`},
		{"/home/ada/Work/", `directory "/home/ada/Work/" is not clean; its clean form is "/home/ada/Work"`},
	}
	for _, tt := range tests {
		t.Run(tt.dir, func(t *testing.T) {
			_, err := h.Pins.Resolve(t.Context(), connect.NewRequest(&orreryv1.PinsResolveRequest{
				Dir: tt.dir, Parents: true, Known: true,
			}))
			assertConnectError(t, err, connect.CodeInvalidArgument, tt.message)
		})
	}
}

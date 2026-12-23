package server_test

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// pinsTestHost is the orrery name of the controller the pin and default tests serve. A session the tests add on this
// host counts toward the pins; a session that names another host counts toward none.
const pinsTestHost = "ada-controller"

// pinsTestHarness holds the clients of one serve that forwards its account, pin and default writes to an engine
// Accounts service over one store. Accounts and Pins are serve's clients, and Store is the store behind both.
type pinsTestHarness struct {
	Accounts orreryv1connect.AccountsClient
	Pins     orreryv1connect.PinsClient
	Store    *store.Store
}

// newPinsTestHarness opens a seeded store at a temporary path, closed when the test ends, and serves the engine
// Accounts service over it on a loopback listener with the fixed engine clock. It then serves a server named
// pinsTestHost whose Sessions reads that store and whose AccountCommands is the engine client, and returns its
// Accounts and Pins clients.
func newPinsTestHarness(t *testing.T) pinsTestHarness {
	t.Helper()
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	st, err := store.Open(t.Context(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close store: %v", err)
		}
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	accounts := &enginehost.Accounts{
		Store: st,
		Now:   func() time.Time { return time.Unix(accountsEngineTime, 0) },
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- enginehost.ServeWith(ctx, ln, enginehost.ServeConfig{Accounts: accounts}) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("ServeWith: %v", err)
		}
	})
	engine := enginev1connect.NewAccountsClient(http.DefaultClient, "http://"+ln.Addr().String())

	handler, err := server.New(server.Config{
		Logins:          []string{allowedLogin},
		HostName:        pinsTestHost,
		Tmux:            newTmuxClient(t),
		Push:            newPushStore(t),
		Sessions:        store.NewReader(path),
		AccountCommands: engine,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	httpClient := &http.Client{Transport: headerTransport{base: http.DefaultTransport, login: allowedLogin}}
	return pinsTestHarness{
		Accounts: orreryv1connect.NewAccountsClient(httpClient, srv.URL),
		Pins:     orreryv1connect.NewPinsClient(httpClient, srv.URL),
		Store:    st,
	}
}

// addPinTestAccount adds a subscription account named name through h and returns its id. The token is invented.
func addPinTestAccount(t *testing.T, h pinsTestHarness, name string) string {
	t.Helper()
	added, err := h.Accounts.Add(t.Context(), connect.NewRequest(&orreryv1.AccountsAddRequest{
		Name: name, Provider: "anthropic", Token: "sk-ant-oat01-" + name,
	}))
	if err != nil {
		t.Fatalf("Add %s: %v", name, err)
	}
	return added.Msg.GetAccount().GetId()
}

// listPinsOf lists the pins through h's Pins client and fails t unless it answers.
func listPinsOf(t *testing.T, h pinsTestHarness) *orreryv1.PinsListResponse {
	t.Helper()
	listed, err := h.Pins.List(t.Context(), connect.NewRequest(&orreryv1.PinsListRequest{}))
	if err != nil {
		t.Fatalf("Pins.List: %v", err)
	}
	return listed.Msg
}

// addPinTestSession stores the engine session add through h's store, dated at the engine clock, and fails t unless it
// is stored.
func addPinTestSession(t *testing.T, h pinsTestHarness, add store.EngineAdd) {
	t.Helper()
	if err := h.Store.ApplyEngine(t.Context(), []store.EngineOp{add}, time.Unix(accountsEngineTime, 0)); err != nil {
		t.Fatalf("store session %s: %v", add.ID, err)
	}
}

func TestDirectoryPinPutAndReplaceThroughServe(t *testing.T) {
	t.Parallel()
	h := newPinsTestHarness(t)
	alpha := addPinTestAccount(t, h, "alpha")
	beta := addPinTestAccount(t, h, "beta")
	const dir = "/home/ada/work/acme"

	put, err := h.Pins.Put(t.Context(), connect.NewRequest(&orreryv1.PinsPutRequest{Dir: dir, Account: alpha}))
	if err != nil {
		t.Fatalf("Put %s: %v", dir, err)
	}
	first := &orreryv1.Pin{Dir: dir, Account: alpha, Created: accountsEngineTime}
	if !proto.Equal(put.Msg.GetPin(), first) {
		t.Fatalf("Put answered %v, want %v", put.Msg.GetPin(), first)
	}
	if got := listPinsOf(t, h); !proto.Equal(got, &orreryv1.PinsListResponse{Pins: []*orreryv1.Pin{first}}) {
		t.Fatalf("List after Put = %v, want the one pin %v", got, first)
	}

	// A second Put on the same directory replaces its pin: the directory keeps one pin, now to beta.
	replaced, err := h.Pins.Put(t.Context(), connect.NewRequest(&orreryv1.PinsPutRequest{Dir: dir, Account: beta}))
	if err != nil {
		t.Fatalf("second Put %s: %v", dir, err)
	}
	second := &orreryv1.Pin{Dir: dir, Account: beta, Created: accountsEngineTime}
	if !proto.Equal(replaced.Msg.GetPin(), second) {
		t.Fatalf("second Put answered %v, want %v", replaced.Msg.GetPin(), second)
	}
	if got := listPinsOf(t, h); !proto.Equal(got, &orreryv1.PinsListResponse{Pins: []*orreryv1.Pin{second}}) {
		t.Fatalf("List after second Put = %v, want the one replaced pin %v", got, second)
	}
}

func TestDirectoryPinMoveAndRefuseHeldThroughServe(t *testing.T) {
	t.Parallel()
	h := newPinsTestHarness(t)
	alpha := addPinTestAccount(t, h, "alpha")
	beta := addPinTestAccount(t, h, "beta")
	const (
		from = "/home/ada/work/a"
		held = "/home/ada/work/b"
		dest = "/home/ada/work/c"
	)
	for _, pin := range []struct{ dir, account string }{{from, alpha}, {held, beta}} {
		if _, err := h.Pins.Put(t.Context(), connect.NewRequest(&orreryv1.PinsPutRequest{
			Dir: pin.dir, Account: pin.account,
		})); err != nil {
			t.Fatalf("Put %s: %v", pin.dir, err)
		}
	}

	moved, err := h.Pins.Put(t.Context(), connect.NewRequest(&orreryv1.PinsPutRequest{
		Dir: dest, Account: alpha, From: from,
	}))
	if err != nil {
		t.Fatalf("Put %s from %s: %v", dest, from, err)
	}
	wantMoved := &orreryv1.Pin{Dir: dest, Account: alpha, Created: accountsEngineTime}
	if !proto.Equal(moved.Msg.GetPin(), wantMoved) {
		t.Fatalf("move answered %v, want %v", moved.Msg.GetPin(), wantMoved)
	}
	wantList := &orreryv1.PinsListResponse{Pins: []*orreryv1.Pin{
		{Dir: held, Account: beta, Created: accountsEngineTime},
		wantMoved,
	}}
	if got := listPinsOf(t, h); !proto.Equal(got, wantList) {
		t.Fatalf("List after move = %v, want %v", got, wantList)
	}

	// dest now holds a pin of its own to alpha, so a pin moved onto it is refused and names alpha by id and by name.
	before := listPinsOf(t, h)
	_, err = h.Pins.Put(t.Context(), connect.NewRequest(&orreryv1.PinsPutRequest{
		Dir: dest, Account: beta, From: held,
	}))
	assertConnectError(t, err, connect.CodeFailedPrecondition, fmt.Sprintf(
		"dir: %s already has a pin to account alpha (%s). Remove or move that pin first.", dest, alpha))
	if got := listPinsOf(t, h); !proto.Equal(got, before) {
		t.Fatalf("List after refused move = %v, want unchanged %v", got, before)
	}

	// A from that names no pin is refused, and moves nothing.
	const missing = "/home/ada/work/missing"
	_, err = h.Pins.Put(t.Context(), connect.NewRequest(&orreryv1.PinsPutRequest{
		Dir: "/home/ada/work/d", Account: beta, From: missing,
	}))
	assertConnectError(t, err, connect.CodeNotFound, "pin: no pin on that directory")
	if got := listPinsOf(t, h); !proto.Equal(got, before) {
		t.Fatalf("List after refused move from a missing pin = %v, want unchanged %v", got, before)
	}
}

func TestDirectoryPinRemoveThroughServe(t *testing.T) {
	t.Parallel()
	h := newPinsTestHarness(t)
	alpha := addPinTestAccount(t, h, "alpha")
	beta := addPinTestAccount(t, h, "beta")
	const (
		removed = "/home/ada/work/a"
		kept    = "/home/ada/work/b"
	)
	for _, pin := range []struct{ dir, account string }{{removed, alpha}, {kept, beta}} {
		if _, err := h.Pins.Put(t.Context(), connect.NewRequest(&orreryv1.PinsPutRequest{
			Dir: pin.dir, Account: pin.account,
		})); err != nil {
			t.Fatalf("Put %s: %v", pin.dir, err)
		}
	}

	if _, err := h.Pins.Remove(t.Context(), connect.NewRequest(&orreryv1.PinsRemoveRequest{Dir: removed})); err != nil {
		t.Fatalf("Remove %s: %v", removed, err)
	}
	wantList := &orreryv1.PinsListResponse{Pins: []*orreryv1.Pin{
		{Dir: kept, Account: beta, Created: accountsEngineTime},
	}}
	if got := listPinsOf(t, h); !proto.Equal(got, wantList) {
		t.Fatalf("List after Remove = %v, want only %v", got, wantList)
	}

	// Removing a directory with no pin of its own is refused, and removes nothing.
	_, err := h.Pins.Remove(t.Context(), connect.NewRequest(&orreryv1.PinsRemoveRequest{Dir: removed}))
	assertConnectError(t, err, connect.CodeNotFound, "pin: no pin on that directory")
	if got := listPinsOf(t, h); !proto.Equal(got, wantList) {
		t.Fatalf("List after refused Remove = %v, want unchanged %v", got, wantList)
	}
}

func TestDirectoryPinRefusesBadDirectoryAndAccountThroughServe(t *testing.T) {
	t.Parallel()
	h := newPinsTestHarness(t)
	alpha := addPinTestAccount(t, h, "alpha")
	before := listPinsOf(t, h)

	refusals := []struct {
		name    string
		call    func() error
		code    connect.Code
		message string
	}{
		{
			name: "relative directory",
			call: func() error {
				_, err := h.Pins.Put(t.Context(), connect.NewRequest(&orreryv1.PinsPutRequest{
					Dir: "work/acme", Account: alpha,
				}))
				return err
			},
			code:    connect.CodeInvalidArgument,
			message: `directory "work/acme" is not absolute`,
		},
		{
			name: "unclean directory",
			call: func() error {
				_, err := h.Pins.Put(t.Context(), connect.NewRequest(&orreryv1.PinsPutRequest{
					Dir: "/home/ada/work/../acme", Account: alpha,
				}))
				return err
			},
			code:    connect.CodeInvalidArgument,
			message: `directory "/home/ada/work/../acme" is not clean; its clean form is "/home/ada/acme"`,
		},
		{
			name: "trailing slash",
			call: func() error {
				_, err := h.Pins.Put(t.Context(), connect.NewRequest(&orreryv1.PinsPutRequest{
					Dir: "/home/ada/work/acme/", Account: alpha,
				}))
				return err
			},
			code:    connect.CodeInvalidArgument,
			message: `directory "/home/ada/work/acme/" is not clean; its clean form is "/home/ada/work/acme"`,
		},
		{
			name: "relative from",
			call: func() error {
				_, err := h.Pins.Put(t.Context(), connect.NewRequest(&orreryv1.PinsPutRequest{
					Dir: "/home/ada/work/acme", Account: alpha, From: "work/a",
				}))
				return err
			},
			code:    connect.CodeInvalidArgument,
			message: `directory "work/a" is not absolute`,
		},
		{
			name: "unknown account",
			call: func() error {
				_, err := h.Pins.Put(t.Context(), connect.NewRequest(&orreryv1.PinsPutRequest{
					Dir: "/home/ada/work/acme", Account: "acct-missing",
				}))
				return err
			},
			code:    connect.CodeNotFound,
			message: "account: unknown id",
		},
		{
			name: "remove relative directory",
			call: func() error {
				_, err := h.Pins.Remove(t.Context(), connect.NewRequest(&orreryv1.PinsRemoveRequest{Dir: "work/acme"}))
				return err
			},
			code:    connect.CodeInvalidArgument,
			message: `directory "work/acme" is not absolute`,
		},
	}
	for _, refusal := range refusals {
		t.Run(refusal.name, func(t *testing.T) {
			t.Parallel()
			assertConnectError(t, refusal.call(), refusal.code, refusal.message)
			if got := listPinsOf(t, h); !proto.Equal(got, before) {
				t.Fatalf("List after refusal = %v, want unchanged %v", got, before)
			}
		})
	}
}

func TestDirectoryPinListCountsConversationsThroughServe(t *testing.T) {
	t.Parallel()
	h := newPinsTestHarness(t)
	alpha := addPinTestAccount(t, h, "alpha")
	beta := addPinTestAccount(t, h, "beta")
	const (
		outer = "/home/ada/work"
		inner = "/home/ada/work/acme"
	)

	// Two conversations on inner, one on outer, and one on no pin, all on this host.
	addPinTestSession(t, h, store.EngineAdd{ID: "api", Dir: inner + "/api", State: "waiting", Host: pinsTestHost})
	addPinTestSession(t, h, store.EngineAdd{ID: "acme", Dir: inner, State: "waiting", Host: pinsTestHost})
	addPinTestSession(t, h, store.EngineAdd{ID: "notes", Dir: outer + "/notes", State: "waiting", Host: pinsTestHost})
	addPinTestSession(t, h, store.EngineAdd{
		ID: "elsewhere", Dir: "/home/ada/elsewhere", State: "done", Host: pinsTestHost,
	})
	// Not counted: a conversation of another host, one with no stored directory, and a step.
	addPinTestSession(t, h, store.EngineAdd{ID: "other", Dir: inner, State: "waiting", Host: "other-host"})
	addPinTestSession(t, h, store.EngineAdd{ID: "undirected", Dir: "", State: "waiting", Host: pinsTestHost})
	addPinTestSession(t, h, store.EngineAdd{
		ID: "stepped", Dir: inner, State: "waiting", Kind: store.KindStep, Host: pinsTestHost,
	})

	if _, err := h.Pins.Put(t.Context(), connect.NewRequest(&orreryv1.PinsPutRequest{
		Dir: outer, Account: beta,
	})); err != nil {
		t.Fatalf("Put %s: %v", outer, err)
	}
	// Put answers the conversations the pin holds once it is stored: the two on inner, which the new pin holds.
	put, err := h.Pins.Put(t.Context(), connect.NewRequest(&orreryv1.PinsPutRequest{
		Dir: inner, Account: alpha,
	}))
	if err != nil {
		t.Fatalf("Put %s: %v", inner, err)
	}
	wantInner := &orreryv1.Pin{Dir: inner, Account: alpha, Created: accountsEngineTime, Conversations: 2}
	if !proto.Equal(put.Msg.GetPin(), wantInner) {
		t.Fatalf("Put answered %v, want %v", put.Msg.GetPin(), wantInner)
	}

	want := &orreryv1.PinsListResponse{
		Pins: []*orreryv1.Pin{
			{Dir: outer, Account: beta, Created: accountsEngineTime, Conversations: 1},
			wantInner,
		},
		DefaultConversations: 1,
	}
	if got := listPinsOf(t, h); !proto.Equal(got, want) {
		t.Fatalf("List = %v, want %v", got, want)
	}
}

package gateway_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/accountroute"
	"github.com/joshsymonds/orrery/internal/gateway"
	"github.com/joshsymonds/orrery/internal/llmroutes"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// The accounts, tokens, keys, directories and panes the directory account tests name. They are invented. The work pin
// holds /home/ada/Work, and so /home/ada/Work/acme; the clients pin holds /home/ada/Clients and names a billed account.
const (
	dirAcctWorkID    = "example-work-account"
	dirAcctAcmeID    = "example-acme-account"
	dirAcctDefaultID = "example-default-account"
	dirAcctBilledID  = "example-billed-account"

	dirAcctWorkToken    = "example-work-grant"
	dirAcctAcmeToken    = "example-acme-grant"
	dirAcctDefaultToken = "example-default-grant"

	dirAcctBilledSeat   = "example-billed-seat"
	dirAcctBilledKey    = "example-billed-api-key"
	dirAcctBilledKeyEnv = "EXAMPLE_BILLED_KEY_FILE"
	dirAcctBravoKey     = "example-bravo-api-key"
	dirAcctBravoKeyEnv  = "EXAMPLE_DIRECTORY_BRAVO_KEY_FILE"

	dirAcctWork     = "/home/ada/Work"
	dirAcctAcme     = "/home/ada/Work/acme"
	dirAcctPersonal = "/home/ada/Personal/notes"
	dirAcctClients  = "/home/ada/Clients"
	dirAcctClient   = "/home/ada/Clients/example-client"

	dirAcctSessionHeader = "X-Claude-Code-Session-Id"
	dirAcctAcmePane      = "example-acme-pane"
	dirAcctPersonalPane  = "example-personal-pane"
	dirAcctClientPane    = "example-client-pane"

	dirAcctBravoBody = `{"model":"model-bravo","max_tokens":16,"messages":[]}`
)

// errDirAcctStore is what a store read is made to fail with, so that a re-read or a directory read fails.
var errDirAcctStore = errors.New("example store read failure")

// dirAcctRegistry is the route registry the directory account tests serve. Its main context forwards through the
// forward seat, except model-bravo, which goes to the inject seat example-bravo. The billed seat is an inject seat that
// a billed account names, and both inject seats send to upstream.
func dirAcctRegistry(upstream string) llmroutes.Registry {
	return llmroutes.Registry{
		DefaultContext: "main",
		Seats: []llmroutes.Seat{
			{ID: "example-forward", AuthMode: llmroutes.AuthForward, Upstream: llmroutes.AnthropicUpstream},
			{
				ID: dirAcctBilledSeat, AuthMode: llmroutes.AuthInject, Upstream: upstream,
				Model: "example-billed-model", APIKeyEnvFile: dirAcctBilledKeyEnv, Billing: "metered",
			},
			{
				ID: "example-bravo", AuthMode: llmroutes.AuthInject, Upstream: upstream,
				Model: "example-bravo-model", APIKeyEnvFile: dirAcctBravoKeyEnv, Billing: "metered",
			},
		},
		Contexts: []llmroutes.Context{{
			ID: "main", DefaultSeat: "example-forward",
			Models: map[string]string{"model-bravo": "example-bravo"},
		}},
	}
}

// dirAcctSnapshot returns the snapshot the directory account tests serve. The pins are the work pin and the clients
// pin, the default account is defaultAccount, and the billed account holds no token. The panes are sessions the
// snapshot maps to their directories.
func dirAcctSnapshot(upstream, defaultAccount string) store.RoutesSnapshot {
	return store.RoutesSnapshot{
		Routes:  dirAcctRegistry(upstream),
		Default: defaultAccount,
		AccountTokens: map[string]string{
			dirAcctWorkID:    dirAcctWorkToken,
			dirAcctAcmeID:    dirAcctAcmeToken,
			dirAcctDefaultID: dirAcctDefaultToken,
		},
		Pins: []accountroute.Pin{
			{Dir: dirAcctWork, Account: dirAcctWorkID, Created: 1},
			{Dir: dirAcctClients, Account: dirAcctBilledID, Created: 2},
		},
		Accounts: map[string]store.AccountRouting{
			dirAcctWorkID:    {Kind: store.KindSubscription},
			dirAcctAcmeID:    {Kind: store.KindSubscription},
			dirAcctDefaultID: {Kind: store.KindSubscription},
			dirAcctBilledID:  {Kind: store.KindBilled, Seat: dirAcctBilledSeat},
		},
		Directories: map[string]string{
			dirAcctAcmePane:     dirAcctAcme,
			dirAcctPersonalPane: dirAcctPersonal,
			dirAcctClientPane:   dirAcctClient,
		},
	}
}

// dirAcctClock is the synthetic clock the directory account tests give the gateway. Its time is fixed, and its waits
// end only when the test sends a tick, so no test waits on the wall clock. Each wait announces itself on waiting, so
// that a test knows when the gateway has finished the re-read a tick began.
type dirAcctClock struct {
	ticks   chan time.Time
	waiting chan struct{}
}

// newDirAcctClock returns a synthetic clock with no tick sent.
func newDirAcctClock() *dirAcctClock {
	return &dirAcctClock{ticks: make(chan time.Time), waiting: make(chan struct{}, 1)}
}

// Now returns the clock's fixed time.
func (c *dirAcctClock) Now() time.Time {
	return time.Unix(1_800_000_000, 0)
}

// After announces that the gateway is waiting, and returns the channel the test sends its ticks on.
func (c *dirAcctClock) After(time.Duration) <-chan time.Time {
	c.waiting <- struct{}{}

	return c.ticks
}

// dirAcctStore is the RoutesReader the directory account tests read. Its snapshot can be replaced between reads, and
// its reads can be made to fail, so that a test changes what the store holds and what a re-read finds.
type dirAcctStore struct {
	mu       sync.Mutex
	snapshot store.RoutesSnapshot
	err      error
}

// RoutesSnapshot answers with the store's snapshot and its read error.
func (s *dirAcctStore) RoutesSnapshot(context.Context) (store.RoutesSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.snapshot, s.err
}

// set makes the next read answer with snapshot.
func (s *dirAcctStore) set(snapshot store.RoutesSnapshot) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.snapshot = snapshot
}

// fail makes the next read answer with err.
func (s *dirAcctStore) fail(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.err = err
}

// newDirAcctGateway returns a loaded Gateway that serves routes, sends every upstream request to upstream, and reads
// its caller key and its seats' keys from the files the test writes.
func newDirAcctGateway(
	t *testing.T,
	routes gateway.RoutesReader,
	upstream string,
	clock *dirAcctClock,
) *gateway.Gateway {
	t.Helper()

	env := map[string]string{
		dirAcctBilledKeyEnv: writeKeyFile(t, dirAcctBilledKey+"\n"),
		dirAcctBravoKeyEnv:  writeKeyFile(t, dirAcctBravoKey+"\n"),
	}
	gw, err := gateway.New(gateway.Config{
		Routes:            routes,
		Ledger:            fakeRecorder{},
		Clock:             clock,
		AnthropicUpstream: upstream,
		Logger:            discardLogger(),
		CallerKeyFile:     writeKeyFile(t, exampleCallerKey),
		Getenv:            func(name string) string { return env[name] },
	})
	if err != nil {
		t.Fatalf("New() = %v", err)
	}
	if err := gw.Load(t.Context()); err != nil {
		t.Fatalf("Load() = %v", err)
	}

	return gw
}

// runReloads starts the gateway's re-read loop on clock. It returns a function that makes one re-read and returns once
// the gateway has finished it, so that a request made after it is served from the re-read snapshot. The loop stops when
// the test ends.
func runReloads(t *testing.T, gw *gateway.Gateway, clock *dirAcctClock) func() {
	t.Helper()

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		gw.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	<-clock.waiting

	return func() {
		clock.ticks <- time.Time{}
		<-clock.waiting
	}
}

// dirAcctFrom returns the headers that name the Claude session a pane request comes from.
func dirAcctFrom(session string) http.Header {
	return http.Header{dirAcctSessionHeader: []string{session}}
}

// dirAcctPost sends one Messages request of body through gw as the caller, with the extra headers, and fails the test
// unless the gateway answers it 200.
func dirAcctPost(t *testing.T, gw *gateway.Gateway, body string, extra http.Header) {
	t.Helper()

	rec := postAsCaller(t, gw, "/v1/messages", body, extra)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; want 200 (body %s)", rec.Code, rec.Body)
	}
}

// lastRequest returns the most recent request the fake Anthropic received, failing the test when it received none.
func lastRequest(t *testing.T, fake *fakeAnthropic) seenRequest {
	t.Helper()

	seen := fake.requests()
	if len(seen) == 0 {
		t.Fatal("the fake Anthropic received no request")
	}

	return seen[len(seen)-1]
}

// wantBearer fails the test unless the request's only Authorization is the bearer token want.
func wantBearer(t *testing.T, got seenRequest, want string) {
	t.Helper()

	if authorization := got.header.Values("Authorization"); !slices.Equal(authorization, []string{"Bearer " + want}) {
		t.Errorf("upstream Authorization = %q; want only the bearer %q", authorization, want)
	}
}

// wantCallerCredential fails the test unless the request carries the caller's own credentials, untouched.
func wantCallerCredential(t *testing.T, got seenRequest) {
	t.Helper()

	if authorization := got.header.Values("Authorization"); !slices.Equal(authorization, []string{callerAuthorization}) {
		t.Errorf("upstream Authorization = %q; want the caller's %q", authorization, callerAuthorization)
	}
	if v := got.header.Get("X-Api-Key"); v != callerKeyHeader {
		t.Errorf("upstream X-Api-Key = %q; want the caller's %q", v, callerKeyHeader)
	}
}

// systemBody returns a Messages request whose system prompt names dir as its working directory, and no session.
func systemBody(dir string) string {
	return fmt.Sprintf(`{"model":"example-plain-model","max_tokens":16,"system":"Primary working directory: %s",`+
		`"messages":[]}`, dir)
}

// pinsByDir returns the account each pin holds, keyed by the pin's directory.
func pinsByDir(pins []accountroute.Pin) map[string]string {
	byDir := make(map[string]string, len(pins))
	for _, pin := range pins {
		byDir[pin.Dir] = pin.Account
	}

	return byDir
}

func TestGatewayDirectoryAccountPinnedPaneSendsPinnedAccountToken(t *testing.T) {
	t.Parallel()

	fake := newFakeAnthropic(t, replyWith(t, http.StatusOK))
	routes := &dirAcctStore{snapshot: dirAcctSnapshot(fake.url(), dirAcctDefaultID)}
	gw := newDirAcctGateway(t, routes, fake.url(), newDirAcctClock())

	dirAcctPost(t, gw, plainBody, dirAcctFrom(dirAcctAcmePane))
	wantBearer(t, lastRequest(t, fake), dirAcctWorkToken)

	dirAcctPost(t, gw, plainBody, dirAcctFrom(dirAcctPersonalPane))
	wantBearer(t, lastRequest(t, fake), dirAcctDefaultToken)
}

func TestGatewayDirectoryAccountNoDefaultKeepsCallerCredentialUnpinned(t *testing.T) {
	t.Parallel()

	fake := newFakeAnthropic(t, replyWith(t, http.StatusOK))
	routes := &dirAcctStore{snapshot: dirAcctSnapshot(fake.url(), "")}
	gw := newDirAcctGateway(t, routes, fake.url(), newDirAcctClock())

	dirAcctPost(t, gw, plainBody, dirAcctFrom(dirAcctAcmePane))
	wantBearer(t, lastRequest(t, fake), dirAcctWorkToken)

	dirAcctPost(t, gw, plainBody, dirAcctFrom(dirAcctPersonalPane))
	wantCallerCredential(t, lastRequest(t, fake))
}

func TestGatewayDirectoryAccountDeeperPinAppliesAfterReload(t *testing.T) {
	t.Parallel()

	fake := newFakeAnthropic(t, replyWith(t, http.StatusOK))
	routes := &dirAcctStore{snapshot: dirAcctSnapshot(fake.url(), dirAcctDefaultID)}
	clock := newDirAcctClock()
	gw := newDirAcctGateway(t, routes, fake.url(), clock)
	reload := runReloads(t, gw, clock)

	dirAcctPost(t, gw, plainBody, dirAcctFrom(dirAcctAcmePane))
	wantBearer(t, lastRequest(t, fake), dirAcctWorkToken)

	deeper := dirAcctSnapshot(fake.url(), dirAcctDefaultID)
	deeper.Pins = append(deeper.Pins, accountroute.Pin{Dir: dirAcctAcme, Account: dirAcctAcmeID, Created: 3})
	routes.set(deeper)

	dirAcctPost(t, gw, plainBody, dirAcctFrom(dirAcctAcmePane))
	wantBearer(t, lastRequest(t, fake), dirAcctWorkToken)

	reload()
	dirAcctPost(t, gw, plainBody, dirAcctFrom(dirAcctAcmePane))
	wantBearer(t, lastRequest(t, fake), dirAcctAcmeToken)
}

func TestGatewayDirectoryAccountChangedDefaultAppliesAfterReload(t *testing.T) {
	t.Parallel()

	fake := newFakeAnthropic(t, replyWith(t, http.StatusOK))
	routes := &dirAcctStore{snapshot: dirAcctSnapshot(fake.url(), dirAcctDefaultID)}
	clock := newDirAcctClock()
	gw := newDirAcctGateway(t, routes, fake.url(), clock)
	reload := runReloads(t, gw, clock)

	dirAcctPost(t, gw, plainBody, dirAcctFrom(dirAcctPersonalPane))
	wantBearer(t, lastRequest(t, fake), dirAcctDefaultToken)

	routes.set(dirAcctSnapshot(fake.url(), dirAcctAcmeID))

	dirAcctPost(t, gw, plainBody, dirAcctFrom(dirAcctPersonalPane))
	wantBearer(t, lastRequest(t, fake), dirAcctDefaultToken)

	reload()
	dirAcctPost(t, gw, plainBody, dirAcctFrom(dirAcctPersonalPane))
	wantBearer(t, lastRequest(t, fake), dirAcctAcmeToken)
}

func TestGatewayDirectoryAccountFailedReloadKeepsLastSnapshot(t *testing.T) {
	t.Parallel()

	fake := newFakeAnthropic(t, replyWith(t, http.StatusOK))
	routes := &dirAcctStore{snapshot: dirAcctSnapshot(fake.url(), dirAcctDefaultID)}
	clock := newDirAcctClock()
	gw := newDirAcctGateway(t, routes, fake.url(), clock)
	reload := runReloads(t, gw, clock)

	routes.set(dirAcctSnapshot(fake.url(), dirAcctAcmeID))
	reload()
	dirAcctPost(t, gw, plainBody, dirAcctFrom(dirAcctPersonalPane))
	wantBearer(t, lastRequest(t, fake), dirAcctAcmeToken)

	routes.set(dirAcctSnapshot(fake.url(), dirAcctWorkID))
	routes.fail(errDirAcctStore)
	reload()
	dirAcctPost(t, gw, plainBody, dirAcctFrom(dirAcctPersonalPane))
	wantBearer(t, lastRequest(t, fake), dirAcctAcmeToken)
}

func TestGatewayDirectoryAccountLoopbackPinIsFirst(t *testing.T) {
	t.Parallel()

	fake := newFakeAnthropic(t, replyWith(t, http.StatusOK))
	routes := &dirAcctStore{snapshot: dirAcctSnapshot(fake.url(), dirAcctDefaultID)}
	gw := newDirAcctGateway(t, routes, fake.url(), newDirAcctClock())

	req := pinRequest(t, "/v1/messages", plainBody, dirAcctAcmeID, loopbackPeer)
	req.Header.Set(dirAcctSessionHeader, dirAcctClientPane)
	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; want 200 for a loopback pin on a billed directory (body %s)", rec.Code, rec.Body)
	}
	got := onlyRequest(t, fake)
	wantBearer(t, got, dirAcctAcmeToken)
	if v := got.header.Values("X-Orrery-Account"); len(v) != 0 {
		t.Errorf("upstream got the account pin %q; want it removed before forwarding", v)
	}
}

func TestGatewayDirectoryAccountBilledDirectoryServedBySeat(t *testing.T) {
	t.Parallel()

	fake := newFakeAnthropic(t, replyWith(t, http.StatusOK))
	routes := &dirAcctStore{snapshot: dirAcctSnapshot(fake.url(), dirAcctDefaultID)}
	gw := newDirAcctGateway(t, routes, fake.url(), newDirAcctClock())

	dirAcctPost(t, gw, plainBody, dirAcctFrom(dirAcctClientPane))

	got := onlyRequest(t, fake)
	wantBearer(t, got, dirAcctBilledKey)
	if v := got.header.Values("X-Api-Key"); len(v) != 0 {
		t.Errorf("upstream got the caller's X-Api-Key %q; want it dropped by the billed seat", v)
	}
}

func TestGatewayDirectoryAccountBilledSeatRequiresCallerKey(t *testing.T) {
	t.Parallel()

	fake := newFakeAnthropic(t, replyWith(t, http.StatusOK))
	routes := &dirAcctStore{snapshot: dirAcctSnapshot(fake.url(), dirAcctDefaultID)}
	gw := newDirAcctGateway(t, routes, fake.url(), newDirAcctClock())

	req := newProxyRequest(t, http.MethodPost, "/v1/messages", plainBody)
	req.Header.Set(dirAcctSessionHeader, dirAcctClientPane)
	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d; want 401 for a billed seat without the caller key", rec.Code)
	}
	if got := errorTypeOf(t, rec.Body.Bytes()); got != "authentication_error" {
		t.Errorf("error type = %q; want authentication_error", got)
	}
	requireNoUpstream(t, fake)
}

func TestGatewayDirectoryAccountBoundSeatKeepsItsOwnKey(t *testing.T) {
	t.Parallel()

	fake := newFakeAnthropic(t, replyWith(t, http.StatusOK))
	routes := &dirAcctStore{snapshot: dirAcctSnapshot(fake.url(), dirAcctDefaultID)}
	gw := newDirAcctGateway(t, routes, fake.url(), newDirAcctClock())

	dirAcctPost(t, gw, dirAcctBravoBody, dirAcctFrom(dirAcctClientPane))

	wantBearer(t, onlyRequest(t, fake), dirAcctBravoKey)
}

func TestGatewayDirectoryAccountModelsSentWithResolvedAccount(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		session string
		want    string
	}{
		{name: "pinned pane", session: dirAcctAcmePane, want: dirAcctWorkToken},
		{name: "unpinned pane", session: dirAcctPersonalPane, want: dirAcctDefaultToken},
		{name: "billed pane sends no token", session: dirAcctClientPane},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			fake := newFakeAnthropic(t, modelsReply(t, http.StatusOK, modelsStubPage))
			routes := &dirAcctStore{snapshot: dirAcctSnapshot(fake.url(), dirAcctDefaultID)}
			gw := newDirAcctGateway(t, routes, fake.url(), newDirAcctClock())

			req := newProxyRequest(t, http.MethodGet, "/v1/models", "")
			req.Header.Set(dirAcctSessionHeader, tc.session)
			rec := httptest.NewRecorder()
			gw.Handler().ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d; want 200 (body %s)", rec.Code, rec.Body)
			}
			if tc.want == "" {
				requireNoUpstream(t, fake)
				return
			}
			wantBearer(t, onlyRequest(t, fake), tc.want)
		})
	}
}

func TestGatewayDirectoryAccountUnreadDirectoryRefusedBeforeUpstream(t *testing.T) {
	t.Parallel()

	fake := newFakeAnthropic(t, replyWith(t, http.StatusOK))
	snapshot := dirAcctSnapshot(fake.url(), dirAcctDefaultID)
	snapshot.Directories = nil
	snapshot.SessionDirectory = func(context.Context, string) (string, bool, error) {
		return "", false, errDirAcctStore
	}
	gw := newDirAcctGateway(t, &dirAcctStore{snapshot: snapshot}, fake.url(), newDirAcctClock())

	req := newProxyRequest(t, http.MethodPost, "/v1/messages", plainBody)
	req.Header.Set(dirAcctSessionHeader, dirAcctPersonalPane)
	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d; want 503 when the session's directory cannot be read", rec.Code)
	}
	requireNoUpstream(t, fake)
}

func TestGatewayDirectoryAccountStoreSnapshotRoutesByPins(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	fake := newFakeAnthropic(t, replyWith(t, http.StatusOK))
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	s, err := store.Open(ctx, path, storetest.NoSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})

	if err := s.ReplaceRoutes(ctx, dirAcctRegistry(fake.url())); err != nil {
		t.Fatalf("ReplaceRoutes: %v", err)
	}
	for _, account := range []store.NewAccount{
		{ID: dirAcctWorkID, Name: "Work", Provider: "anthropic", Token: dirAcctWorkToken, Created: 1},
		{ID: dirAcctDefaultID, Name: "Default", Provider: "anthropic", Token: dirAcctDefaultToken, Created: 2},
		{ID: dirAcctBilledID, Name: "Client", Provider: "example-provider", Seat: dirAcctBilledSeat, Created: 3},
	} {
		if _, err := s.AddAccount(ctx, account); err != nil {
			t.Fatalf("AddAccount %s: %v", account.ID, err)
		}
	}
	if err := s.SetDefault(ctx, dirAcctDefaultID); err != nil {
		t.Fatalf("SetDefault: %v", err)
	}
	for _, pin := range []accountroute.Pin{
		{Dir: dirAcctWork, Account: dirAcctWorkID, Created: 4},
		{Dir: dirAcctClients, Account: dirAcctBilledID, Created: 5},
	} {
		if _, err := s.PutPin(ctx, pin, ""); err != nil {
			t.Fatalf("PutPin %s: %v", pin.Dir, err)
		}
	}

	routes := store.NewReader(path)
	snap, err := routes.RoutesSnapshot(ctx)
	if err != nil {
		t.Fatalf("RoutesSnapshot: %v", err)
	}
	wantPins := map[string]string{dirAcctWork: dirAcctWorkID, dirAcctClients: dirAcctBilledID}
	if got := pinsByDir(snap.Pins); !maps.Equal(got, wantPins) {
		t.Errorf("snapshot pins = %v; want %v", got, wantPins)
	}
	if snap.Default != dirAcctDefaultID {
		t.Errorf("snapshot default = %q; want %q", snap.Default, dirAcctDefaultID)
	}
	wantBilled := store.AccountRouting{Kind: store.KindBilled, Seat: dirAcctBilledSeat}
	if got := snap.Accounts[dirAcctBilledID]; got != wantBilled {
		t.Errorf("snapshot routing of the billed account = %+v; want %+v", got, wantBilled)
	}

	gw := newDirAcctGateway(t, routes, fake.url(), newDirAcctClock())
	dirAcctPost(t, gw, systemBody(dirAcctAcme), nil)
	wantBearer(t, lastRequest(t, fake), dirAcctWorkToken)

	dirAcctPost(t, gw, systemBody(dirAcctClient), nil)
	wantBearer(t, lastRequest(t, fake), dirAcctBilledKey)
}

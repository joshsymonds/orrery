package server_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/gateway"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/llmroutes"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// The markers every call carries. pinsNoTokenToken is an invented setup-token and pinsNoTokenKey an invented API key,
// the one the inject seat's key file holds. The token variants below all start with pinsNoTokenToken, so a leak of any
// of them is found. pinsNoTokenCallerKey is the invented key a caller presents to the gateway.
const (
	pinsNoTokenToken     = "sk-ant-oat01-pins-marker-3e8a1f"
	pinsNoTokenKey       = "sk-ant-api03-pins-marker-9c4d7b"
	pinsNoTokenCallerKey = "synthetic-pins-caller-key"
)

// The invented host, instants, seats, directories and names of the test. The limit resets lie far in the future, since
// serve judges limit questions by the system clock and orreryd by pinsNoTokenNow.
const (
	pinsNoTokenHost          = "example-host"
	pinsNoTokenNow     int64 = 1_700_000_000
	pinsNoTokenAgo     int64 = 100
	pinsNoTokenDay     int64 = 86_400
	pinsNoTokenReset   int64 = 4_000_000_000
	pinsNoTokenReset2  int64 = 4_000_003_600
	pinsNoTokenLate    int64 = 60
	pinsNoTokenPartial       = 0.3
	pinsNoTokenFull          = 1.0

	pinsNoTokenForwardSeat  = "seat-pins-forward"
	pinsNoTokenServeSeat    = "seat-pins-serve"
	pinsNoTokenEngineSeat   = "seat-pins-engine"
	pinsNoTokenMissingSeat  = "seat-pins-missing"
	pinsNoTokenContext      = "ctx-pins"
	pinsNoTokenModel        = "model-pins"
	pinsNoTokenKeyEnv       = "PINS_NO_TOKEN_KEY_FILE"
	pinsNoTokenCallerHeader = "X-Patchbay-Key"
	pinsNoTokenProvider     = "anthropic"
	pinsNoTokenPlan         = "marker-plan"
	pinsNoTokenGreen        = "green"
	pinsNoTokenLavender     = "lavender"
	pinsNoTokenExampleModel = "example-model"
	pinsNoTokenWorkDir      = "/example/work-one"
	pinsNoTokenOtherDir     = "/example/other"
	pinsNoTokenScratchDir   = "/example/scratch"
	pinsNoTokenRelative     = "work/acme"
	pinsNoTokenUnknownGroup = "grp-unknown"
	pinsNoTokenUnknownAcct  = "acct-unknown"
	pinsNoTokenBody         = `{"model":"model-pins","max_tokens":16,"messages":[]}`
	pinsNoTokenReply        = `{"id":"msg-pins-example","type":"message","role":"assistant","model":"example-model",` +
		`"content":[],"stop_reason":"end_turn","usage":{"input_tokens":3,"output_tokens":2}}`
)

// The refusal messages the calls answer with, as the contract words them.
const (
	pinsNoTokenNameEmpty        = "name: empty"
	pinsNoTokenTokenSpace       = "token: empty or holds whitespace"
	pinsNoTokenAccountUnknown   = "account: unknown id"
	pinsNoTokenGroupUnknown     = "group: unknown id"
	pinsNoTokenPinUnknown       = "pin: no pin on that directory"
	pinsNoTokenRelativeDir      = `directory "work/acme" is not absolute`
	pinsNoTokenDefaultHeld      = "account: is the default account. Unset or move the default first."
	pinsNoTokenStoreUnavailable = "account store unavailable"
	pinsNoTokenUsageUnavailable = "usage ledger unavailable"
	pinsNoTokenAccountWindow    = "account window ends before it starts"
	pinsNoTokenDirectoryWindow  = "directory window ends before it starts"
	pinsNoTokenLifted           = "limit has lifted"
	pinsNoTokenAnswered         = "it was answered already"
)

// pinsNoTokenSurface is one serve's clients: the Accounts, Pins, Routes and Usage services it answers.
type pinsNoTokenSurface struct {
	accounts orreryv1connect.AccountsClient
	pins     orreryv1connect.PinsClient
	routes   orreryv1connect.RoutesClient
	usage    orreryv1connect.UsageClient
}

// pinsNoTokenFixture is the world every call is sent into: one store and the ledger beside it, orreryd's Accounts
// service on its socket, serve with its store and ledger, a bare serve with neither, and the gateway that reads the
// inject seat's key file. The fields after the clients are the ids the calls name, set as the calls create them.
type pinsNoTokenFixture struct {
	t           *testing.T
	logs        *noTokenLogs
	storePath   string
	ledgerPath  string
	upstreamURL string
	st          *store.Store
	led         *ledger.Ledger
	gw          *gateway.Gateway
	engine      enginev1connect.AccountsClient
	serve       pinsNoTokenSurface
	bare        pinsNoTokenSurface

	work, other, billedServe, billedEngine string
	scratchServe, scratchEngine            string
	groupWork, groupOther                  string
	groupScratch, groupScratchEngine       string
}

// pinsNoTokenClock is the gateway's clock. Now is pinsNoTokenNow, and no wait ever fires.
type pinsNoTokenClock struct{}

// Now returns pinsNoTokenNow as a time.
func (pinsNoTokenClock) Now() time.Time {
	return time.Unix(pinsNoTokenNow, 0)
}

// After returns a channel that never receives.
func (pinsNoTokenClock) After(time.Duration) <-chan time.Time {
	return make(chan time.Time)
}

// pinsNoTokenRouter is the notice route the engine's limit questions raise through. The test reads no notice, so the
// route keeps none.
type pinsNoTokenRouter struct{}

// Notify keeps nothing.
func (pinsNoTokenRouter) Notify(context.Context, route.Notice) {}

// Changed keeps nothing.
func (pinsNoTokenRouter) Changed(notice.Key) {}

// Seen keeps nothing.
func (pinsNoTokenRouter) Seen(context.Context, notice.Key, int64) {}

// pinsNoTokenNoTimer is a timer that never fires, so the engine's limit questions wait on no wall clock.
func pinsNoTokenNoTimer(time.Duration) (<-chan time.Time, func() bool) {
	return make(chan time.Time), func() bool { return true }
}

// newPinsNoTokenFixture returns the fixture the test runs in, with its store, ledger, fake upstream, engine socket,
// both serves and gateway started. The gateway is loaded once the route registry is stored.
func newPinsNoTokenFixture(t *testing.T) *pinsNoTokenFixture {
	t.Helper()
	storePath := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, storePath)
	ledgerPath := ledger.Path(storePath)
	logs := &noTokenLogs{}
	logger := slog.New(slog.NewTextHandler(logs, nil))

	st, err := store.Open(t.Context(), storePath, storetest.NoSync(), store.WithLogger(logger))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close store: %v", err)
		}
	})
	led, err := ledger.Open(t.Context(), ledgerPath)
	if err != nil {
		t.Fatalf("ledger.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := led.Close(); err != nil {
			t.Errorf("Close ledger: %v", err)
		}
	})

	upstream := newPinsNoTokenUpstream(t)
	keyPath := pinsNoTokenFile(t, pinsNoTokenKey+"\n")
	callerPath := pinsNoTokenFile(t, pinsNoTokenCallerKey+"\n")
	gw, err := gateway.New(gateway.Config{
		Routes:        store.NewReader(storePath),
		Ledger:        led,
		Readings:      ledger.NewReader(ledgerPath),
		Clock:         pinsNoTokenClock{},
		Logger:        logger,
		Client:        upstream.Client(),
		CallerKeyFile: callerPath,
		Getenv: func(name string) string {
			if name == pinsNoTokenKeyEnv {
				return keyPath
			}
			return ""
		},
	})
	if err != nil {
		t.Fatalf("gateway.New: %v", err)
	}

	engine := pinsNoTokenEngine(t, st, storePath, ledgerPath, logger)
	serve := pinsNoTokenSurfaceOf(t, server.Config{
		Logins: []string{allowedLogin}, HostName: pinsNoTokenHost, Tmux: newTmuxClient(t), Push: newPushStore(t),
		Sessions: store.NewReader(storePath), Ledger: ledger.NewReader(ledgerPath), AccountCommands: engine,
	})
	bare := pinsNoTokenSurfaceOf(t, server.Config{
		Logins: []string{allowedLogin}, HostName: pinsNoTokenHost, Tmux: newTmuxClient(t), Push: newPushStore(t),
		AccountCommands: engine,
	})
	return &pinsNoTokenFixture{
		t: t, logs: logs, storePath: storePath, ledgerPath: ledgerPath, upstreamURL: upstream.URL,
		st: st, led: led, gw: gw, engine: engine, serve: serve, bare: bare,
	}
}

// newPinsNoTokenUpstream starts a fake Anthropic that fails the test unless the request carries the seat's key as its
// bearer, and answers with a reply that holds usage. It closes when the test ends.
func newPinsNoTokenUpstream(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+pinsNoTokenKey {
			t.Errorf("upstream request does not carry the inject seat's key")
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		if _, err := io.WriteString(w, pinsNoTokenReply); err != nil {
			t.Errorf("write the fake upstream's reply: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// pinsNoTokenFile writes contents to a new file in a temporary directory and returns its path.
func pinsNoTokenFile(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	return path
}

// pinsNoTokenEngine serves the engine's Accounts service over st and storePath on a loopback listener, with the limit
// questions of pinsNoTokenHost, and returns the client that calls it. The server stops at cleanup.
func pinsNoTokenEngine(
	t *testing.T,
	st *store.Store,
	storePath, ledgerPath string,
	logger *slog.Logger,
) enginev1connect.AccountsClient {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	now := func() time.Time { return time.Unix(pinsNoTokenNow, 0) }
	questions := enginehost.NewLimitQuestions(enginehost.LimitQuestionsConfig{
		Host:     pinsNoTokenHost,
		Reader:   store.NewReader(storePath),
		Readings: ledger.NewReader(ledgerPath),
		Answers:  st,
		Route:    pinsNoTokenRouter{},
		Now:      now,
		NewTimer: pinsNoTokenNoTimer,
		Logger:   logger,
	})
	accounts := &enginehost.Accounts{Store: st, Now: now, Questions: questions}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- enginehost.ServeWith(ctx, ln, enginehost.ServeConfig{Accounts: accounts}) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("ServeWith: %v", err)
		}
	})
	return enginev1connect.NewAccountsClient(http.DefaultClient, "http://"+ln.Addr().String())
}

// pinsNoTokenSurfaceOf serves the handler cfg builds and returns the clients that call it. The server stops at cleanup.
func pinsNoTokenSurfaceOf(t *testing.T, cfg server.Config) pinsNoTokenSurface {
	t.Helper()
	handler, err := server.New(cfg)
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	client := &http.Client{Transport: headerTransport{base: http.DefaultTransport, login: allowedLogin}}
	return pinsNoTokenSurface{
		accounts: orreryv1connect.NewAccountsClient(client, srv.URL),
		pins:     orreryv1connect.NewPinsClient(client, srv.URL),
		routes:   orreryv1connect.NewRoutesClient(client, srv.URL),
		usage:    orreryv1connect.NewUsageClient(client, srv.URL),
	}
}

// pinsNoTokenRegistry returns the route registry the test stores: a forward seat, two inject seats on upstream, one for
// the billed account serve adds and one for the billed account orreryd's socket adds, and the context ctx-pins, which
// sends the requested model through the serve seat and every other request through the forward seat. Every seat is
// invented.
func pinsNoTokenRegistry(upstream string) llmroutes.Registry {
	return llmroutes.Registry{
		DefaultContext: pinsNoTokenContext,
		Seats: []llmroutes.Seat{
			{ID: pinsNoTokenForwardSeat, AuthMode: llmroutes.AuthForward, Upstream: llmroutes.AnthropicUpstream},
			pinsNoTokenInjectSeat(pinsNoTokenServeSeat, upstream),
			pinsNoTokenInjectSeat(pinsNoTokenEngineSeat, upstream),
		},
		Contexts: []llmroutes.Context{{
			ID: pinsNoTokenContext, DefaultSeat: pinsNoTokenForwardSeat,
			Models: map[string]string{pinsNoTokenModel: pinsNoTokenServeSeat},
		}},
	}
}

// pinsNoTokenInjectSeat returns a metered inject seat with id on upstream, whose key file pinsNoTokenKeyEnv names.
func pinsNoTokenInjectSeat(id, upstream string) llmroutes.Seat {
	return llmroutes.Seat{
		ID: id, AuthMode: llmroutes.AuthInject, Upstream: upstream, Model: pinsNoTokenExampleModel,
		Billing: "metered", APIKeyEnvFile: pinsNoTokenKeyEnv,
	}
}

// pinsNoTokenAccepted fails the test unless a call answered without an error. It checks the answer for both markers and
// returns it.
func pinsNoTokenAccepted[M any, PM interface {
	*M
	proto.Message
}](
	fx *pinsNoTokenFixture,
	where string,
	resp *connect.Response[M],
	err error,
) *M {
	fx.t.Helper()
	if err != nil {
		fx.t.Fatalf("%s: %v", where, err)
	}
	wire, marshalErr := protojson.Marshal(PM(resp.Msg))
	if marshalErr != nil {
		fx.t.Fatalf("%s: marshal the answer: %v", where, marshalErr)
	}
	fx.leak(where+" answer", string(wire))
	return resp.Msg
}

// refuse fails the test unless err is a connect error with code and message. It checks the error's text and each of its
// details for both markers.
func (fx *pinsNoTokenFixture) refuse(where string, err error, code connect.Code, message string) {
	fx.t.Helper()
	var connectErr *connect.Error
	if !errors.As(err, &connectErr) {
		fx.t.Fatalf("%s: err = %v, want a connect error", where, err)
	}
	if connectErr.Code() != code || connectErr.Message() != message {
		fx.t.Fatalf("%s: err = %v, want %v %q", where, err, code, message)
	}
	fx.leak(where+" error", err.Error())
	for _, detail := range connectErr.Details() {
		fx.leak(where+" error detail", string(detail.Bytes()))
	}
}

// refuseNaming fails the test unless err is a FailedPrecondition that names part, and checks its text for both markers.
func (fx *pinsNoTokenFixture) refuseNaming(where string, err error, part string) {
	fx.t.Helper()
	if err == nil || connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), part) {
		fx.t.Fatalf("%s: err = %v, want FailedPrecondition naming %q", where, err, part)
	}
	fx.leak(where+" error", err.Error())
}

// leak fails the test when text holds the token or the key. where names the text.
func (fx *pinsNoTokenFixture) leak(where, text string) {
	fx.t.Helper()
	if strings.Contains(text, pinsNoTokenToken) {
		fx.t.Errorf("%s holds the token", where)
	}
	if strings.Contains(text, pinsNoTokenKey) {
		fx.t.Errorf("%s holds the key", where)
	}
}

// pinsNoTokenHolds reports whether the file at path holds marker. A file that does not exist holds nothing.
func pinsNoTokenHolds(t *testing.T, path, marker string) bool {
	t.Helper()
	contents, err := os.ReadFile(filepath.Clean(path))
	if errors.Is(err, os.ErrNotExist) {
		return false
	}
	if err != nil {
		t.Fatalf("read %s: %v", filepath.Base(path), err)
	}
	return bytes.Contains(contents, []byte(marker))
}

// reading writes a request of account on dir that ran pinsNoTokenAgo seconds before pinsNoTokenNow, reporting its 5h
// claim with status, utilization and reset.
func (fx *pinsNoTokenFixture) reading(account, dir, status string, utilization float64, reset int64) {
	fx.t.Helper()
	ctx := fx.t.Context()
	started := pinsNoTokenNow - pinsNoTokenAgo
	id, err := fx.led.Start(ctx, ledger.Start{
		Account: account, Seat: pinsNoTokenServeSeat, Context: pinsNoTokenContext,
		RequestedModel: pinsNoTokenExampleModel, Directory: dir, ResolvedAccount: account, StartedAt: started,
	})
	if err != nil {
		fx.t.Fatalf("ledger Start: %v", err)
	}
	claim := ledger.Claim{Name: "5h", Status: status, Utilization: new(utilization), Reset: new(reset)}
	if err := fx.led.Finish(ctx, id, ledger.Finish{
		CompletedAt: started, ResolvedModel: pinsNoTokenExampleModel, Claims: []ledger.Claim{claim},
	}); err != nil {
		fx.t.Fatalf("ledger Finish: %v", err)
	}
}

// TestPinsNoTokenAnywhere sends a marker token and the marker key an inject seat reads through every account, group,
// pin, default, limit, usage and removal call, on serve and on orreryd's socket, accepted and refused. It fails on any
// answer, error or captured log line that holds the token or the key, on any ledger file that holds the token, and on
// any store or ledger file that holds the key. It also checks that the key shows only as the fingerprint the gateway
// recorded.
func TestPinsNoTokenAnywhere(t *testing.T) {
	fx := newPinsNoTokenFixture(t)
	fx.addRoutesAndWork()
	fx.addBilled()
	fx.readKey()
	fx.groupsServe()
	fx.groupsServeMembers()
	fx.groupsEngine()
	fx.groupsEngineMembers()
	fx.pins()
	fx.defaults()
	fx.limits()
	fx.usage()
	fx.removals()
	fx.reads()
	fx.checkStored()
}

// addRoutesAndWork stores the route registry, the subscription account work through serve, and the subscription account
// other through orreryd's socket, each with the marker token. The refusals of the engine's Add are sent too.
func (fx *pinsNoTokenFixture) addRoutesAndWork() {
	fx.t.Helper()
	ctx := fx.t.Context()

	replaced, err := fx.serve.routes.Replace(ctx, connect.NewRequest(&orreryv1.RoutesReplaceRequest{
		Registry: llmroutes.ToProto(pinsNoTokenRegistry(fx.upstreamURL)),
	}))
	pinsNoTokenAccepted(fx, "serve Routes.Replace", replaced, err)

	added, err := fx.serve.accounts.Add(ctx, connect.NewRequest(&orreryv1.AccountsAddRequest{
		Name: "Marker work", Provider: pinsNoTokenProvider, Plan: pinsNoTokenPlan, Token: pinsNoTokenToken,
	}))
	fx.work = pinsNoTokenAccepted(fx, "serve Add work", added, err).GetAccount().GetId()

	other, err := fx.engine.AddAccount(ctx, connect.NewRequest(&enginev1.AddAccountRequest{
		Name: "Marker other", Provider: pinsNoTokenProvider, Plan: pinsNoTokenPlan, Token: pinsNoTokenToken + "-other",
	}))
	fx.other = pinsNoTokenAccepted(fx, "engine AddAccount other", other, err).GetAccount().GetId()
	_, err = fx.engine.AddAccount(ctx, connect.NewRequest(&enginev1.AddAccountRequest{
		Name: "Marker other tail", Provider: pinsNoTokenProvider, Token: pinsNoTokenToken + " tail",
	}))
	fx.refuse("engine AddAccount with interior whitespace in the token", err,
		connect.CodeInvalidArgument, pinsNoTokenTokenSpace)
}

// addBilled stores the billed account on each inject seat, one through orreryd's socket and one through serve, with the
// refusals of each Add. The seats name no token and the second Add on a named seat is refused.
func (fx *pinsNoTokenFixture) addBilled() {
	fx.t.Helper()
	ctx := fx.t.Context()

	_, err := fx.engine.AddAccount(ctx, connect.NewRequest(&enginev1.AddAccountRequest{
		Provider: pinsNoTokenProvider, Seat: pinsNoTokenEngineSeat,
	}))
	fx.refuse("engine AddAccount billed without a name", err, connect.CodeInvalidArgument, pinsNoTokenNameEmpty)
	_, err = fx.engine.AddAccount(ctx, connect.NewRequest(&enginev1.AddAccountRequest{
		Name: "Marker billed", Provider: pinsNoTokenProvider, Token: pinsNoTokenToken, Seat: pinsNoTokenEngineSeat,
	}))
	fx.refuse("engine AddAccount billed holding a token", err, connect.CodeInvalidArgument,
		`seat "seat-pins-engine": a billed account holds no token`)
	_, err = fx.engine.AddAccount(ctx, connect.NewRequest(&enginev1.AddAccountRequest{
		Name: "Marker billed", Provider: pinsNoTokenProvider, Seat: pinsNoTokenMissingSeat,
	}))
	fx.refuse("engine AddAccount billed on a seat the registry lacks", err, connect.CodeInvalidArgument,
		`seat "seat-pins-missing": the route registry has no such seat`)
	engineBilled, err := fx.engine.AddAccount(ctx, connect.NewRequest(&enginev1.AddAccountRequest{
		Name: "Marker billed engine", Provider: pinsNoTokenProvider, Plan: pinsNoTokenPlan, Seat: pinsNoTokenEngineSeat,
	}))
	fx.billedEngine = pinsNoTokenAccepted(fx, "engine AddAccount billed", engineBilled, err).GetAccount().GetId()

	_, err = fx.serve.accounts.Add(ctx, connect.NewRequest(&orreryv1.AccountsAddRequest{
		Name: "Marker billed serve", Provider: pinsNoTokenProvider, Token: pinsNoTokenToken, Seat: pinsNoTokenServeSeat,
	}))
	fx.refuse("serve Add billed holding a token", err, connect.CodeInvalidArgument,
		`seat "seat-pins-serve": a billed account holds no token`)
	_, err = fx.serve.accounts.Add(ctx, connect.NewRequest(&orreryv1.AccountsAddRequest{
		Name: "Marker billed twice", Provider: pinsNoTokenProvider, Seat: pinsNoTokenEngineSeat,
	}))
	fx.refuse("serve Add billed on a seat already named", err, connect.CodeInvalidArgument,
		`seat "seat-pins-engine": already named by another billed account`)
	_, err = fx.serve.accounts.Add(ctx, connect.NewRequest(&orreryv1.AccountsAddRequest{
		Name: "Marker billed missing", Provider: pinsNoTokenProvider, Seat: pinsNoTokenMissingSeat,
	}))
	fx.refuse("serve Add billed on a seat the registry lacks", err, connect.CodeInvalidArgument,
		`seat "seat-pins-missing": the route registry has no such seat`)
	billedServe, err := fx.serve.accounts.Add(ctx, connect.NewRequest(&orreryv1.AccountsAddRequest{
		Name: "Marker billed serve", Provider: pinsNoTokenProvider, Plan: pinsNoTokenPlan, Seat: pinsNoTokenServeSeat,
	}))
	fx.billedServe = pinsNoTokenAccepted(fx, "serve Add billed", billedServe, err).GetAccount().GetId()
}

// readKey sends one request through the serve seat's inject model. The gateway reads the seat's key file, sends the
// request on to the fake upstream with the key, and records the key's fingerprint in the ledger.
func (fx *pinsNoTokenFixture) readKey() {
	fx.t.Helper()
	if err := fx.gw.Load(fx.t.Context()); err != nil {
		fx.t.Fatalf("gateway Load: %v", err)
	}
	req := httptest.NewRequestWithContext(fx.t.Context(), http.MethodPost, "/v1/messages",
		strings.NewReader(pinsNoTokenBody))
	req.Header.Set(pinsNoTokenCallerHeader, pinsNoTokenCallerKey)
	rec := httptest.NewRecorder()
	fx.gw.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		fx.t.Fatalf("gateway status = %d, want 200 for a request that presents the caller key", rec.Code)
	}
	fx.leak("gateway answer", rec.Body.String())
}

// groupsServe creates the groups through serve, renames and recolours the scratch group, and orders the groups, each
// call sent accepted and refused.
func (fx *pinsNoTokenFixture) groupsServe() {
	fx.t.Helper()
	ctx := fx.t.Context()
	accounts := fx.serve.accounts

	work, err := accounts.AddGroup(ctx, connect.NewRequest(&orreryv1.AccountsAddGroupRequest{
		Name: "Marker work", Colour: "blue",
	}))
	fx.groupWork = pinsNoTokenAccepted(fx, "serve AddGroup work", work, err).GetGroup().GetId()
	other, err := accounts.AddGroup(ctx, connect.NewRequest(&orreryv1.AccountsAddGroupRequest{
		Name: "Marker other", Colour: "teal",
	}))
	fx.groupOther = pinsNoTokenAccepted(fx, "serve AddGroup other", other, err).GetGroup().GetId()
	scratch, err := accounts.AddGroup(ctx, connect.NewRequest(&orreryv1.AccountsAddGroupRequest{
		Name: "Marker scratch", Colour: pinsNoTokenGreen,
	}))
	fx.groupScratch = pinsNoTokenAccepted(fx, "serve AddGroup scratch", scratch, err).GetGroup().GetId()
	_, err = accounts.AddGroup(ctx, connect.NewRequest(&orreryv1.AccountsAddGroupRequest{Colour: pinsNoTokenGreen}))
	fx.refuse("serve AddGroup without a name", err, connect.CodeInvalidArgument, pinsNoTokenNameEmpty)

	renamed, err := accounts.RenameGroup(ctx, connect.NewRequest(&orreryv1.AccountsRenameGroupRequest{
		Id: fx.groupScratch, Name: "Marker scratch renamed",
	}))
	pinsNoTokenAccepted(fx, "serve RenameGroup", renamed, err)
	_, err = accounts.RenameGroup(ctx, connect.NewRequest(&orreryv1.AccountsRenameGroupRequest{
		Id: pinsNoTokenUnknownGroup, Name: "Marker renamed",
	}))
	fx.refuse("serve RenameGroup of an unknown group", err, connect.CodeNotFound, pinsNoTokenGroupUnknown)

	recoloured, err := accounts.RecolourGroup(ctx, connect.NewRequest(&orreryv1.AccountsRecolourGroupRequest{
		Id: fx.groupScratch, Colour: pinsNoTokenLavender,
	}))
	pinsNoTokenAccepted(fx, "serve RecolourGroup", recoloured, err)
	_, err = accounts.RecolourGroup(ctx, connect.NewRequest(&orreryv1.AccountsRecolourGroupRequest{
		Id: pinsNoTokenUnknownGroup, Colour: pinsNoTokenLavender,
	}))
	fx.refuse("serve RecolourGroup of an unknown group", err, connect.CodeNotFound, pinsNoTokenGroupUnknown)

	ordered, err := accounts.OrderGroups(ctx, connect.NewRequest(&orreryv1.AccountsOrderGroupsRequest{
		Ids: []string{fx.groupOther, fx.groupWork, fx.groupScratch},
	}))
	pinsNoTokenAccepted(fx, "serve OrderGroups", ordered, err)
	_, err = accounts.OrderGroups(ctx, connect.NewRequest(&orreryv1.AccountsOrderGroupsRequest{
		Ids: []string{fx.groupWork, fx.groupOther},
	}))
	fx.refuse("serve OrderGroups missing a group", err, connect.CodeInvalidArgument, groupOrderRefusal)
}

// groupsServeMembers puts the work account in its group through serve, and removes the scratch group, each call sent
// accepted and refused.
func (fx *pinsNoTokenFixture) groupsServeMembers() {
	fx.t.Helper()
	ctx := fx.t.Context()
	accounts := fx.serve.accounts

	setGroup, err := accounts.SetGroup(ctx, connect.NewRequest(&orreryv1.AccountsSetGroupRequest{
		Account: fx.work, Group: fx.groupWork,
	}))
	pinsNoTokenAccepted(fx, "serve SetGroup", setGroup, err)
	_, err = accounts.SetGroup(ctx, connect.NewRequest(&orreryv1.AccountsSetGroupRequest{
		Account: pinsNoTokenUnknownAcct, Group: fx.groupWork,
	}))
	fx.refuse("serve SetGroup of an unknown account", err, connect.CodeNotFound, pinsNoTokenAccountUnknown)
	_, err = accounts.SetGroup(ctx, connect.NewRequest(&orreryv1.AccountsSetGroupRequest{
		Account: fx.work, Group: pinsNoTokenUnknownGroup,
	}))
	fx.refuse("serve SetGroup into an unknown group", err, connect.CodeNotFound, pinsNoTokenGroupUnknown)

	removed, err := accounts.RemoveGroup(ctx, connect.NewRequest(&orreryv1.AccountsRemoveGroupRequest{
		Id: fx.groupScratch,
	}))
	pinsNoTokenAccepted(fx, "serve RemoveGroup", removed, err)
	_, err = accounts.RemoveGroup(ctx, connect.NewRequest(&orreryv1.AccountsRemoveGroupRequest{
		Id: fx.groupScratch,
	}))
	fx.refuse("serve RemoveGroup of a group already removed", err, connect.CodeNotFound, pinsNoTokenGroupUnknown)
}

// groupsEngine creates a group through orreryd's socket, renames and recolours it, and orders the groups, each call
// sent accepted and refused.
func (fx *pinsNoTokenFixture) groupsEngine() {
	fx.t.Helper()
	ctx := fx.t.Context()

	added, err := fx.engine.AddGroup(ctx, connect.NewRequest(&enginev1.AddGroupRequest{
		Name: "Marker engine", Colour: pinsNoTokenGreen,
	}))
	fx.groupScratchEngine = pinsNoTokenAccepted(fx, "engine AddGroup", added, err).GetGroup().GetId()
	_, err = fx.engine.AddGroup(ctx, connect.NewRequest(&enginev1.AddGroupRequest{Colour: pinsNoTokenGreen}))
	fx.refuse("engine AddGroup without a name", err, connect.CodeInvalidArgument, pinsNoTokenNameEmpty)

	renamed, err := fx.engine.RenameGroup(ctx, connect.NewRequest(&enginev1.RenameGroupRequest{
		Id: fx.groupScratchEngine, Name: "Marker engine renamed",
	}))
	pinsNoTokenAccepted(fx, "engine RenameGroup", renamed, err)
	_, err = fx.engine.RenameGroup(ctx, connect.NewRequest(&enginev1.RenameGroupRequest{
		Id: pinsNoTokenUnknownGroup, Name: "Marker renamed",
	}))
	fx.refuse("engine RenameGroup of an unknown group", err, connect.CodeNotFound, pinsNoTokenGroupUnknown)

	recoloured, err := fx.engine.RecolourGroup(ctx, connect.NewRequest(&enginev1.RecolourGroupRequest{
		Id: fx.groupScratchEngine, Colour: pinsNoTokenLavender,
	}))
	pinsNoTokenAccepted(fx, "engine RecolourGroup", recoloured, err)
	_, err = fx.engine.RecolourGroup(ctx, connect.NewRequest(&enginev1.RecolourGroupRequest{
		Id: pinsNoTokenUnknownGroup, Colour: pinsNoTokenLavender,
	}))
	fx.refuse("engine RecolourGroup of an unknown group", err, connect.CodeNotFound, pinsNoTokenGroupUnknown)

	ordered, err := fx.engine.OrderGroups(ctx, connect.NewRequest(&enginev1.OrderGroupsRequest{
		Ids: []string{fx.groupOther, fx.groupWork, fx.groupScratchEngine},
	}))
	pinsNoTokenAccepted(fx, "engine OrderGroups", ordered, err)
	_, err = fx.engine.OrderGroups(ctx, connect.NewRequest(&enginev1.OrderGroupsRequest{
		Ids: []string{fx.groupWork, fx.groupOther},
	}))
	fx.refuse("engine OrderGroups missing a group", err, connect.CodeInvalidArgument, groupOrderRefusal)
}

// groupsEngineMembers puts the other account in its group, and removes the engine's group, through orreryd's socket,
// each call sent accepted and refused.
func (fx *pinsNoTokenFixture) groupsEngineMembers() {
	fx.t.Helper()
	ctx := fx.t.Context()

	setGroup, err := fx.engine.SetAccountGroup(ctx, connect.NewRequest(&enginev1.SetAccountGroupRequest{
		Account: fx.other, Group: fx.groupOther,
	}))
	pinsNoTokenAccepted(fx, "engine SetAccountGroup", setGroup, err)
	_, err = fx.engine.SetAccountGroup(ctx, connect.NewRequest(&enginev1.SetAccountGroupRequest{
		Account: pinsNoTokenUnknownAcct, Group: fx.groupOther,
	}))
	fx.refuse("engine SetAccountGroup of an unknown account", err, connect.CodeNotFound, pinsNoTokenAccountUnknown)
	_, err = fx.engine.SetAccountGroup(ctx, connect.NewRequest(&enginev1.SetAccountGroupRequest{
		Account: fx.other, Group: pinsNoTokenUnknownGroup,
	}))
	fx.refuse("engine SetAccountGroup into an unknown group", err, connect.CodeNotFound, pinsNoTokenGroupUnknown)

	removed, err := fx.engine.RemoveGroup(ctx, connect.NewRequest(&enginev1.RemoveGroupRequest{
		Id: fx.groupScratchEngine,
	}))
	pinsNoTokenAccepted(fx, "engine RemoveGroup", removed, err)
	_, err = fx.engine.RemoveGroup(ctx, connect.NewRequest(&enginev1.RemoveGroupRequest{
		Id: fx.groupScratchEngine,
	}))
	fx.refuse("engine RemoveGroup of a group already removed", err, connect.CodeNotFound, pinsNoTokenGroupUnknown)
}

// pins pins the work directory to the work account through serve, and the other directory to the other account through
// orreryd's socket, and pins the scratch directory to the other account through serve, each call sent accepted and
// refused.
func (fx *pinsNoTokenFixture) pins() {
	fx.t.Helper()
	ctx := fx.t.Context()

	put, err := fx.serve.pins.Put(ctx, connect.NewRequest(&orreryv1.PinsPutRequest{
		Dir: pinsNoTokenWorkDir, Account: fx.work,
	}))
	pinsNoTokenAccepted(fx, "serve Pins.Put", put, err)
	_, err = fx.serve.pins.Put(ctx, connect.NewRequest(&orreryv1.PinsPutRequest{
		Dir: pinsNoTokenRelative, Account: fx.work,
	}))
	fx.refuse("serve Pins.Put of a relative directory", err, connect.CodeInvalidArgument, pinsNoTokenRelativeDir)
	_, err = fx.serve.pins.Put(ctx, connect.NewRequest(&orreryv1.PinsPutRequest{
		Dir: pinsNoTokenScratchDir, Account: pinsNoTokenUnknownAcct,
	}))
	fx.refuse("serve Pins.Put to an unknown account", err, connect.CodeNotFound, pinsNoTokenAccountUnknown)

	enginePut, err := fx.engine.PutPin(ctx, connect.NewRequest(&enginev1.PutPinRequest{
		Dir: pinsNoTokenOtherDir, Account: fx.other,
	}))
	pinsNoTokenAccepted(fx, "engine PutPin", enginePut, err)
	_, err = fx.engine.PutPin(ctx, connect.NewRequest(&enginev1.PutPinRequest{
		Dir: pinsNoTokenRelative, Account: fx.other,
	}))
	fx.refuse("engine PutPin of a relative directory", err, connect.CodeInvalidArgument, pinsNoTokenRelativeDir)
	_, err = fx.engine.PutPin(ctx, connect.NewRequest(&enginev1.PutPinRequest{
		Dir: pinsNoTokenScratchDir, Account: pinsNoTokenUnknownAcct,
	}))
	fx.refuse("engine PutPin to an unknown account", err, connect.CodeNotFound, pinsNoTokenAccountUnknown)

	scratch, err := fx.serve.pins.Put(ctx, connect.NewRequest(&orreryv1.PinsPutRequest{
		Dir: pinsNoTokenScratchDir, Account: fx.other,
	}))
	pinsNoTokenAccepted(fx, "serve Pins.Put scratch", scratch, err)
}

// defaults sets the default account through serve and then through orreryd's socket, the work account last, each call
// sent accepted and refused.
func (fx *pinsNoTokenFixture) defaults() {
	fx.t.Helper()
	ctx := fx.t.Context()

	set, err := fx.serve.accounts.SetDefault(ctx, connect.NewRequest(&orreryv1.AccountsSetDefaultRequest{
		Account: fx.other,
	}))
	pinsNoTokenAccepted(fx, "serve SetDefault", set, err)
	_, err = fx.serve.accounts.SetDefault(ctx, connect.NewRequest(&orreryv1.AccountsSetDefaultRequest{
		Account: pinsNoTokenUnknownAcct,
	}))
	fx.refuse("serve SetDefault to an unknown account", err, connect.CodeNotFound, pinsNoTokenAccountUnknown)

	engineSet, err := fx.engine.SetDefault(ctx, connect.NewRequest(&enginev1.SetDefaultRequest{Account: fx.work}))
	pinsNoTokenAccepted(fx, "engine SetDefault", engineSet, err)
	_, err = fx.engine.SetDefault(ctx, connect.NewRequest(&enginev1.SetDefaultRequest{
		Account: pinsNoTokenUnknownAcct,
	}))
	fx.refuse("engine SetDefault to an unknown account", err, connect.CodeNotFound, pinsNoTokenAccountUnknown)
}

// limits judges the work account's limit: the first question is listed through serve, answered through orreryd's socket
// with the other account, and the second, at a later reset, is answered through serve with the wait and refused a
// second time through orreryd's socket. Each call is sent accepted and refused.
func (fx *pinsNoTokenFixture) limits() {
	fx.t.Helper()
	ctx := fx.t.Context()
	fx.reading(fx.work, pinsNoTokenWorkDir, "rejected", pinsNoTokenFull, pinsNoTokenReset)
	fx.reading(fx.other, pinsNoTokenOtherDir, "allowed", pinsNoTokenPartial, pinsNoTokenReset)
	conversation := store.EngineAdd{
		ID: "example-session-pins", Dir: pinsNoTokenWorkDir, State: "waiting", Host: pinsNoTokenHost,
	}
	if err := fx.st.ApplyEngine(ctx, []store.EngineOp{conversation}, time.Unix(pinsNoTokenNow, 0)); err != nil {
		fx.t.Fatalf("ApplyEngine: %v", err)
	}

	listed, err := fx.serve.accounts.LimitQuestions(ctx, connect.NewRequest(&orreryv1.AccountsLimitQuestionsRequest{}))
	questions := pinsNoTokenAccepted(fx, "serve LimitQuestions", listed, err).GetQuestions()
	if len(questions) != 1 || questions[0].GetAccount() != fx.work || questions[0].GetReset_() != pinsNoTokenReset {
		fx.t.Fatalf("LimitQuestions = %v, want the one question about the work account's limit", questions)
	}

	_, err = fx.serve.accounts.AnswerLimit(ctx, connect.NewRequest(&orreryv1.AccountsAnswerLimitRequest{
		Account: fx.work, Reset_: pinsNoTokenReset + pinsNoTokenLate, Choice: fx.other,
	}))
	fx.refuseNaming("serve AnswerLimit to a limit that has lifted", err, pinsNoTokenLifted)
	_, err = fx.engine.AnswerLimit(ctx, connect.NewRequest(&enginev1.AnswerLimitRequest{
		Account: fx.work, Reset_: pinsNoTokenReset + pinsNoTokenLate, Choice: fx.other,
	}))
	fx.refuseNaming("engine AnswerLimit to a limit that has lifted", err, pinsNoTokenLifted)
	answered, err := fx.engine.AnswerLimit(ctx, connect.NewRequest(&enginev1.AnswerLimitRequest{
		Account: fx.work, Reset_: pinsNoTokenReset, Choice: fx.other,
	}))
	pinsNoTokenAccepted(fx, "engine AnswerLimit to the other account", answered, err)
	fx.expectNoQuestions("serve LimitQuestions after the answer")

	fx.reading(fx.work, pinsNoTokenWorkDir, "rejected", pinsNoTokenFull, pinsNoTokenReset2)
	waited, err := fx.serve.accounts.AnswerLimit(ctx, connect.NewRequest(&orreryv1.AccountsAnswerLimitRequest{
		Account: fx.work, Reset_: pinsNoTokenReset2,
	}))
	pinsNoTokenAccepted(fx, "serve AnswerLimit to wait", waited, err)
	_, err = fx.engine.AnswerLimit(ctx, connect.NewRequest(&enginev1.AnswerLimitRequest{
		Account: fx.work, Reset_: pinsNoTokenReset2, Choice: fx.other,
	}))
	fx.refuseNaming("engine AnswerLimit a second time", err, pinsNoTokenAnswered)
	fx.expectNoQuestions("serve LimitQuestions after the wait")

	_, err = fx.bare.accounts.LimitQuestions(ctx, connect.NewRequest(&orreryv1.AccountsLimitQuestionsRequest{}))
	fx.refuse("bare LimitQuestions", err, connect.CodeUnavailable, pinsNoTokenStoreUnavailable)
}

// expectNoQuestions fails the test unless serve lists no open limit question.
func (fx *pinsNoTokenFixture) expectNoQuestions(where string) {
	fx.t.Helper()
	listed, err := fx.serve.accounts.LimitQuestions(fx.t.Context(),
		connect.NewRequest(&orreryv1.AccountsLimitQuestionsRequest{}))
	if questions := pinsNoTokenAccepted(fx, where, listed, err).GetQuestions(); len(questions) != 0 {
		fx.t.Fatalf("%s = %v, want none", where, questions)
	}
}

// usage reads the account spend, the account use and the directory totals through serve, and through the bare serve
// that has no ledger, each call sent accepted and refused.
func (fx *pinsNoTokenFixture) usage() {
	fx.t.Helper()
	ctx := fx.t.Context()
	from := pinsNoTokenNow - pinsNoTokenDay

	spend, err := fx.serve.usage.AccountSpend(ctx, connect.NewRequest(&orreryv1.UsageAccountSpendRequest{
		To: pinsNoTokenNow,
	}))
	pinsNoTokenAccepted(fx, "serve AccountSpend", spend, err)
	_, err = fx.bare.usage.AccountSpend(ctx, connect.NewRequest(&orreryv1.UsageAccountSpendRequest{
		To: pinsNoTokenNow,
	}))
	fx.refuse("bare AccountSpend", err, connect.CodeUnavailable, pinsNoTokenUsageUnavailable)

	use, err := fx.serve.usage.AccountUse(ctx, connect.NewRequest(&orreryv1.UsageAccountUseRequest{
		From: from, To: pinsNoTokenNow,
	}))
	pinsNoTokenAccepted(fx, "serve AccountUse", use, err)
	_, err = fx.serve.usage.AccountUse(ctx, connect.NewRequest(&orreryv1.UsageAccountUseRequest{
		From: pinsNoTokenNow, To: pinsNoTokenNow - pinsNoTokenAgo,
	}))
	fx.refuse("serve AccountUse over a reversed window", err, connect.CodeInvalidArgument, pinsNoTokenAccountWindow)
	_, err = fx.bare.usage.AccountUse(ctx, connect.NewRequest(&orreryv1.UsageAccountUseRequest{
		From: from, To: pinsNoTokenNow,
	}))
	fx.refuse("bare AccountUse", err, connect.CodeUnavailable, pinsNoTokenUsageUnavailable)

	totals, err := fx.serve.usage.DirectoryTotals(ctx, connect.NewRequest(&orreryv1.UsageDirectoryTotalsRequest{
		From: from, To: pinsNoTokenNow,
	}))
	pinsNoTokenAccepted(fx, "serve DirectoryTotals", totals, err)
	_, err = fx.serve.usage.DirectoryTotals(ctx, connect.NewRequest(&orreryv1.UsageDirectoryTotalsRequest{
		From: pinsNoTokenNow, To: pinsNoTokenNow - pinsNoTokenAgo,
	}))
	fx.refuse("serve DirectoryTotals over a reversed window", err, connect.CodeInvalidArgument,
		pinsNoTokenDirectoryWindow)
	_, err = fx.bare.usage.DirectoryTotals(ctx, connect.NewRequest(&orreryv1.UsageDirectoryTotalsRequest{
		From: from, To: pinsNoTokenNow,
	}))
	fx.refuse("bare DirectoryTotals", err, connect.CodeUnavailable, pinsNoTokenUsageUnavailable)
}

// removals adds a scratch account through each surface and removes it, refuses to remove the default account, and
// removes the scratch directory's pin and the other directory's pin, each call sent accepted and refused.
func (fx *pinsNoTokenFixture) removals() {
	fx.t.Helper()
	ctx := fx.t.Context()

	scratch, err := fx.serve.accounts.Add(ctx, connect.NewRequest(&orreryv1.AccountsAddRequest{
		Name: "Marker scratch", Provider: pinsNoTokenProvider, Token: pinsNoTokenToken + "-scratch",
	}))
	fx.scratchServe = pinsNoTokenAccepted(fx, "serve Add scratch", scratch, err).GetAccount().GetId()
	removed, err := fx.serve.accounts.Remove(ctx, connect.NewRequest(&orreryv1.AccountsRemoveRequest{
		Id: fx.scratchServe,
	}))
	pinsNoTokenAccepted(fx, "serve Remove scratch", removed, err)
	_, err = fx.serve.accounts.Remove(ctx, connect.NewRequest(&orreryv1.AccountsRemoveRequest{Id: fx.work}))
	fx.refuse("serve Remove of the default account", err, connect.CodeFailedPrecondition, pinsNoTokenDefaultHeld)

	engineScratch, err := fx.engine.AddAccount(ctx, connect.NewRequest(&enginev1.AddAccountRequest{
		Name: "Marker scratch engine", Provider: pinsNoTokenProvider, Token: pinsNoTokenToken + "-scratch-engine",
	}))
	fx.scratchEngine = pinsNoTokenAccepted(fx, "engine AddAccount scratch", engineScratch, err).GetAccount().GetId()
	engineRemoved, err := fx.engine.RemoveAccount(ctx, connect.NewRequest(&enginev1.RemoveAccountRequest{
		Id: fx.scratchEngine,
	}))
	pinsNoTokenAccepted(fx, "engine RemoveAccount", engineRemoved, err)
	_, err = fx.engine.RemoveAccount(ctx, connect.NewRequest(&enginev1.RemoveAccountRequest{Id: fx.work}))
	fx.refuse(
		"engine RemoveAccount of the default account",
		err,
		connect.CodeFailedPrecondition,
		pinsNoTokenDefaultHeld,
	)

	pinRemoved, err := fx.serve.pins.Remove(ctx, connect.NewRequest(&orreryv1.PinsRemoveRequest{
		Dir: pinsNoTokenScratchDir,
	}))
	pinsNoTokenAccepted(fx, "serve Pins.Remove", pinRemoved, err)
	_, err = fx.serve.pins.Remove(ctx, connect.NewRequest(&orreryv1.PinsRemoveRequest{Dir: pinsNoTokenRelative}))
	fx.refuse("serve Pins.Remove of a relative directory", err, connect.CodeInvalidArgument, pinsNoTokenRelativeDir)
	_, err = fx.serve.pins.Remove(ctx, connect.NewRequest(&orreryv1.PinsRemoveRequest{
		Dir: pinsNoTokenScratchDir,
	}))
	fx.refuse("serve Pins.Remove of a pin already removed", err, connect.CodeNotFound, pinsNoTokenPinUnknown)

	enginePinRemoved, err := fx.engine.RemovePin(ctx, connect.NewRequest(&enginev1.RemovePinRequest{
		Dir: pinsNoTokenOtherDir,
	}))
	pinsNoTokenAccepted(fx, "engine RemovePin", enginePinRemoved, err)
	_, err = fx.engine.RemovePin(ctx, connect.NewRequest(&enginev1.RemovePinRequest{Dir: pinsNoTokenOtherDir}))
	fx.refuse("engine RemovePin of a pin already removed", err, connect.CodeNotFound, pinsNoTokenPinUnknown)
}

// reads lists the accounts and the pins through serve, and resolves the work directory, each call sent accepted and
// refused, and the bare serve refuses each read. The billed account of the serve seat holds the fingerprint of the
// key the gateway read, and the billed account of orreryd's seat holds none.
func (fx *pinsNoTokenFixture) reads() {
	fx.t.Helper()
	ctx := fx.t.Context()

	listed, err := fx.serve.accounts.List(ctx, connect.NewRequest(&orreryv1.AccountsListRequest{}))
	fingerprints := fingerprintsOf(pinsNoTokenAccepted(fx, "serve List", listed, err).GetAccounts())
	if got, want := fingerprints[fx.billedServe], billedKeyFingerprint(pinsNoTokenKey); got != want {
		fx.t.Fatalf("serve seat's fingerprint = %q, want %q, the fingerprint of the key read", got, want)
	}
	if got := fingerprints[fx.billedEngine]; got != "" {
		fx.t.Fatalf("engine seat's fingerprint = %q, want none: its key was never read", got)
	}

	pinsListed, err := fx.serve.pins.List(ctx, connect.NewRequest(&orreryv1.PinsListRequest{}))
	pinsNoTokenAccepted(fx, "serve Pins.List", pinsListed, err)
	_, err = fx.bare.pins.List(ctx, connect.NewRequest(&orreryv1.PinsListRequest{}))
	fx.refuse("bare Pins.List", err, connect.CodeUnavailable, pinsNoTokenStoreUnavailable)

	resolved, err := fx.serve.pins.Resolve(ctx, connect.NewRequest(&orreryv1.PinsResolveRequest{
		Dir: pinsNoTokenWorkDir, Known: true,
	}))
	pinsNoTokenAccepted(fx, "serve Pins.Resolve", resolved, err)
	_, err = fx.serve.pins.Resolve(ctx, connect.NewRequest(&orreryv1.PinsResolveRequest{
		Dir: pinsNoTokenRelative, Parents: true, Known: true,
	}))
	fx.refuse("serve Pins.Resolve of a relative directory", err, connect.CodeInvalidArgument, pinsNoTokenRelativeDir)
	_, err = fx.bare.pins.Resolve(ctx, connect.NewRequest(&orreryv1.PinsResolveRequest{
		Dir: pinsNoTokenWorkDir, Known: true,
	}))
	fx.refuse("bare Pins.Resolve", err, connect.CodeUnavailable, pinsNoTokenStoreUnavailable)
}

// checkStored checks what the test can read after the calls: the fingerprint the ledger holds for the serve seat, the
// log the test captured, and the bytes of each store and ledger file with its write-ahead log. The key marker is in
// none of them. The token marker is in none of the ledger's files, though the store holds the token by design.
func (fx *pinsNoTokenFixture) checkStored() {
	fx.t.Helper()
	keys, err := ledger.NewReader(fx.ledgerPath).SeatKeys(fx.t.Context())
	if err != nil {
		fx.t.Fatalf("SeatKeys: %v", err)
	}
	if got, want := keys[pinsNoTokenServeSeat].Fingerprint, billedKeyFingerprint(pinsNoTokenKey); got != want {
		fx.t.Fatalf("ledger seat key fingerprint = %q, want %q", got, want)
	}

	fx.leak("captured log", fx.logs.String())
	for _, path := range []string{fx.storePath, fx.storePath + "-wal", fx.ledgerPath, fx.ledgerPath + "-wal"} {
		if pinsNoTokenHolds(fx.t, path, pinsNoTokenKey) {
			fx.t.Errorf("%s holds the key", filepath.Base(path))
		}
	}
	for _, path := range []string{fx.ledgerPath, fx.ledgerPath + "-wal"} {
		if pinsNoTokenHolds(fx.t, path, pinsNoTokenToken) {
			fx.t.Errorf("%s holds the token", filepath.Base(path))
		}
	}
}

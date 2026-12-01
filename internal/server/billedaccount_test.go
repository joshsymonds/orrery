package server_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/llmroutes"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// The invented seats and keys of the billed-account tests. The seat ids are the ones billedRegistry names.
const (
	billedMeteredSeat      = "seat-metered"
	billedForwardSeat      = "seat-forward"
	billedSubscriptionSeat = "seat-subscription"
	billedSelfHostedSeat   = "seat-self-hosted"
	billedSigV4Seat        = "seat-sigv4"
	billedKeyOne           = "synthetic-key-one"
	billedKeyTwo           = "synthetic-key-two"
	billedSigV4Key         = "synthetic-key-sigv4"
	billedOnlyBillable     = "only a metered inject or a sigv4 seat can be billed"
)

// billedHarness is one serve whose account commands reach an engine Accounts service over one store, and whose ledger
// reader reads the ledger file at LedgerPath. Accounts and Routes are serve's clients, Store is the store behind both,
// and Path is the store's file.
type billedHarness struct {
	Accounts   orreryv1connect.AccountsClient
	Routes     orreryv1connect.RoutesClient
	Store      *store.Store
	Path       string
	LedgerPath string
}

// newBilledHarness is newAccountsHarness with serve's ledger reader set: it creates an empty ledger file beside the
// store, and serves its reader with the store. The engine Accounts service runs on the fixed engine clock.
func newBilledHarness(t *testing.T) billedHarness {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "orrery.db")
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
	ledgerPath := filepath.Join(dir, "ledger.db")
	led, err := ledger.Open(t.Context(), ledgerPath)
	if err != nil {
		t.Fatalf("ledger.Open: %v", err)
	}
	if err = led.Close(); err != nil {
		t.Fatalf("Close ledger: %v", err)
	}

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
		Tmux:            newTmuxClient(t),
		Push:            newPushStore(t),
		Sessions:        store.NewReader(path),
		Ledger:          ledger.NewReader(ledgerPath),
		AccountCommands: engine,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	httpClient := &http.Client{Transport: headerTransport{base: http.DefaultTransport, login: allowedLogin}}
	return billedHarness{
		Accounts:   orreryv1connect.NewAccountsClient(httpClient, srv.URL),
		Routes:     orreryv1connect.NewRoutesClient(httpClient, srv.URL),
		Store:      st,
		Path:       path,
		LedgerPath: ledgerPath,
	}
}

// billedRegistry returns the route registry the tests replace the stored one with. It holds a forward seat, a metered
// inject seat whose billing is meteredBilling, an inject seat billed as subscription, one billed as self_hosted, and a
// sigv4 seat, and the context ctx-billed, which sends through the forward seat. Every seat is invented. The seats are
// in id order, as the store returns them.
func billedRegistry(meteredBilling string) llmroutes.Registry {
	const endpoint = "https://models.example.test"
	return llmroutes.Registry{
		DefaultContext: "ctx-billed",
		Seats: []llmroutes.Seat{
			{ID: billedForwardSeat, AuthMode: llmroutes.AuthForward, Upstream: llmroutes.AnthropicUpstream},
			{
				ID: billedMeteredSeat, AuthMode: llmroutes.AuthInject, Upstream: endpoint, Model: "example-model",
				Billing: meteredBilling, APIKeyEnvFile: "EXAMPLE_API_KEY",
			},
			{
				ID: billedSelfHostedSeat, AuthMode: llmroutes.AuthInject, Upstream: endpoint,
				Billing: "self_hosted", APIKeyEnvFile: "EXAMPLE_API_KEY",
			},
			{
				ID: billedSigV4Seat, AuthMode: llmroutes.AuthSigV4, AWSProfile: "example-profile",
				AWSRegion: "example-region-1", ModelMapEnvFile: "EXAMPLE_MODEL_MAP",
			},
			{
				ID: billedSubscriptionSeat, AuthMode: llmroutes.AuthInject, Upstream: endpoint,
				Billing: "subscription", APIKeyEnvFile: "EXAMPLE_API_KEY",
			},
		},
		Contexts: []llmroutes.Context{{ID: "ctx-billed", DefaultSeat: billedForwardSeat}},
	}
}

// billedKeyFingerprint returns the first 12 lowercase hex characters of the SHA-256 of key. It is the fingerprint the
// gateway records for a seat whose key it read. The test computes it itself, so it checks the rule, not the store's
// helper.
func billedKeyFingerprint(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])[:12]
}

// recordSeatKey records in the ledger file at path the fingerprint of key for seat, at the unix second at, as the
// gateway does after it reads a seat's key.
func recordSeatKey(t *testing.T, path, seat, key string, at int64) {
	t.Helper()
	led, err := ledger.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("ledger.Open: %v", err)
	}
	if err = led.RecordSeatKey(t.Context(), seat, billedKeyFingerprint(key), at); err != nil {
		t.Fatalf("RecordSeatKey %s: %v", seat, err)
	}
	if err = led.Close(); err != nil {
		t.Fatalf("Close ledger: %v", err)
	}
}

// replaceBilledRoutes replaces the stored registry with reg through h's Routes client, and returns the error it
// answers.
func replaceBilledRoutes(t *testing.T, h billedHarness, reg llmroutes.Registry) error {
	t.Helper()
	_, err := h.Routes.Replace(t.Context(), connect.NewRequest(&orreryv1.RoutesReplaceRequest{
		Registry: llmroutes.ToProto(reg),
	}))
	return err
}

// listBilledAccounts lists the accounts through h's Accounts client and fails t unless it answers.
func listBilledAccounts(t *testing.T, h billedHarness) []*orreryv1.Account {
	t.Helper()
	listed, err := h.Accounts.List(t.Context(), connect.NewRequest(&orreryv1.AccountsListRequest{}))
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	return listed.Msg.GetAccounts()
}

// addBilledAccount adds a billed account naming seat through h's Accounts client, and returns the account it answers.
func addBilledAccount(t *testing.T, h billedHarness, name, seat string) *orreryv1.Account {
	t.Helper()
	added, err := h.Accounts.Add(t.Context(), connect.NewRequest(&orreryv1.AccountsAddRequest{
		Name: name, Provider: "synthetic-provider", Plan: "synthetic-label", Seat: seat,
	}))
	if err != nil {
		t.Fatalf("Add %s: %v", seat, err)
	}
	return added.Msg.GetAccount()
}

// billedWantRefusal fails t unless err is a connect error with code InvalidArgument and exactly message.
func billedWantRefusal(t *testing.T, where string, err error, message string) {
	t.Helper()
	var connectErr *connect.Error
	if !errors.As(err, &connectErr) {
		t.Fatalf("%s: err = %v, want a connect error", where, err)
	}
	if connectErr.Code() != connect.CodeInvalidArgument || connectErr.Message() != message {
		t.Fatalf("%s: err = %v, want %v %q", where, err, connect.CodeInvalidArgument, message)
	}
}

func TestBilledAccountAddWithSeat(t *testing.T) {
	t.Parallel()
	h := newBilledHarness(t)
	if err := replaceBilledRoutes(t, h, billedRegistry("metered")); err != nil {
		t.Fatalf("Replace: %v", err)
	}
	added := addBilledAccount(t, h, "Synthetic billed", billedMeteredSeat)
	want := &orreryv1.Account{
		Id:       added.GetId(),
		Name:     "Synthetic billed",
		Provider: "synthetic-provider",
		Plan:     "synthetic-label",
		Created:  accountsEngineTime,
		Kind:     store.KindBilled,
		Seat:     billedMeteredSeat,
	}
	if !proto.Equal(added, want) {
		t.Fatalf("Add answered %v, want %v", added, want)
	}
	if listed := listBilledAccounts(t, h); len(listed) != 1 || !proto.Equal(listed[0], want) {
		t.Fatalf("List answered %v, want the one billed account %v", listed, want)
	}
	snap, err := store.NewReader(h.Path).RoutesSnapshot(t.Context())
	if err != nil {
		t.Fatalf("RoutesSnapshot: %v", err)
	}
	if token, ok := snap.AccountTokens[added.GetId()]; !ok || token != "" {
		t.Fatalf("billed account's stored token = %q, present %t, want an empty token", token, ok)
	}

	sigv4 := addBilledAccount(t, h, "Synthetic sigv4", billedSigV4Seat)
	if sigv4.GetKind() != store.KindBilled || sigv4.GetSeat() != billedSigV4Seat {
		t.Fatalf("sigv4 Add answered kind %q seat %q, want a billed account on %s",
			sigv4.GetKind(), sigv4.GetSeat(), billedSigV4Seat)
	}
}

func TestBilledAccountAddRefusals(t *testing.T) {
	t.Parallel()
	billedAdd := func(seat string) *orreryv1.AccountsAddRequest {
		return &orreryv1.AccountsAddRequest{Name: "Synthetic", Provider: "synthetic-provider", Seat: seat}
	}
	cases := []struct {
		name    string
		req     *orreryv1.AccountsAddRequest
		message string
	}{
		{
			name: "token beside a seat",
			req: &orreryv1.AccountsAddRequest{
				Name: "Synthetic", Provider: "synthetic-provider", Token: "sk-ant-oat01-synthetic",
				Seat: billedMeteredSeat,
			},
			message: `seat "seat-metered": a billed account holds no token`,
		},
		{
			name:    "seat the registry does not have",
			req:     billedAdd("seat-missing"),
			message: `seat "seat-missing": the route registry has no such seat`,
		},
		{
			name:    "forward seat",
			req:     billedAdd(billedForwardSeat),
			message: `seat "seat-forward": auth mode "forward" and billing ""; ` + billedOnlyBillable,
		},
		{
			name:    "inject seat billed as subscription",
			req:     billedAdd(billedSubscriptionSeat),
			message: `seat "seat-subscription": auth mode "inject" and billing "subscription"; ` + billedOnlyBillable,
		},
		{
			name:    "inject seat billed as self_hosted",
			req:     billedAdd(billedSelfHostedSeat),
			message: `seat "seat-self-hosted": auth mode "inject" and billing "self_hosted"; ` + billedOnlyBillable,
		},
		{
			name:    "no provider",
			req:     &orreryv1.AccountsAddRequest{Name: "Synthetic", Seat: billedMeteredSeat},
			message: "provider: empty",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newBilledHarness(t)
			if err := replaceBilledRoutes(t, h, billedRegistry("metered")); err != nil {
				t.Fatalf("Replace: %v", err)
			}
			_, err := h.Accounts.Add(t.Context(), connect.NewRequest(tc.req))
			billedWantRefusal(t, "serve Add", err, tc.message)
			if listed := listBilledAccounts(t, h); len(listed) != 0 {
				t.Fatalf("refused Add stored %v, want no accounts", listed)
			}
		})
	}
}

func TestBilledAccountAddRefusesSeatNamedTwice(t *testing.T) {
	t.Parallel()
	h := newBilledHarness(t)
	if err := replaceBilledRoutes(t, h, billedRegistry("metered")); err != nil {
		t.Fatalf("Replace: %v", err)
	}
	first := addBilledAccount(t, h, "Synthetic first", billedMeteredSeat)
	_, err := h.Accounts.Add(t.Context(), connect.NewRequest(&orreryv1.AccountsAddRequest{
		Name: "Synthetic second", Provider: "synthetic-provider", Seat: billedMeteredSeat,
	}))
	billedWantRefusal(t, "serve Add of a named seat", err,
		`seat "seat-metered": already named by another billed account`)
	listed := listBilledAccounts(t, h)
	if len(listed) != 1 || listed[0].GetId() != first.GetId() {
		t.Fatalf("List answered %v, want only the first billed account %s", listed, first.GetId())
	}
}

func TestBilledAccountRoutesReplaceRefuses(t *testing.T) {
	t.Parallel()
	h := newBilledHarness(t)
	if err := replaceBilledRoutes(t, h, billedRegistry("metered")); err != nil {
		t.Fatalf("Replace: %v", err)
	}
	billed := addBilledAccount(t, h, "Synthetic billed", billedMeteredSeat)

	dropped := billedRegistry("metered")
	dropped.Seats = slices.DeleteFunc(dropped.Seats, func(seat llmroutes.Seat) bool {
		return seat.ID == billedMeteredSeat
	})
	err := replaceBilledRoutes(t, h, dropped)
	billedWantRefusal(t, "serve Replace dropping a seat", err,
		`routes: seat "seat-metered", which billed account `+billed.GetId()+" names, is dropped")

	unbillable := billedRegistry("subscription")
	err = replaceBilledRoutes(t, h, unbillable)
	billedWantRefusal(t, "serve Replace making a seat unbillable", err,
		`routes: seat "seat-metered", which billed account `+billed.GetId()+
			" names, is no longer a metered inject or a sigv4 seat")

	got, err := h.Routes.Get(t.Context(), connect.NewRequest(&orreryv1.RoutesGetRequest{}))
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !proto.Equal(got.Msg.GetRegistry(), llmroutes.ToProto(billedRegistry("metered"))) {
		t.Fatalf("Get answered %v after the refusals, want the registry stored before them", got.Msg.GetRegistry())
	}
}

func TestBilledAccountFingerprintFromLedger(t *testing.T) {
	t.Parallel()
	h := newBilledHarness(t)
	if err := replaceBilledRoutes(t, h, billedRegistry("metered")); err != nil {
		t.Fatalf("Replace: %v", err)
	}
	metered := addBilledAccount(t, h, "Synthetic metered", billedMeteredSeat)
	sigv4 := addBilledAccount(t, h, "Synthetic sigv4", billedSigV4Seat)

	stored, err := h.Store.Accounts(t.Context())
	if err != nil {
		t.Fatalf("store Accounts: %v", err)
	}
	for _, account := range stored {
		if account.Fingerprint != "" {
			t.Fatalf("billed account %s stored fingerprint %q, want empty", account.ID, account.Fingerprint)
		}
	}
	if got := fingerprintsOf(listBilledAccounts(t, h)); got[metered.GetId()] != "" || got[sigv4.GetId()] != "" {
		t.Fatalf("fingerprints before any key was read = %v, want none", got)
	}

	const at int64 = 1_700_000_700
	recordSeatKey(t, h.LedgerPath, billedMeteredSeat, billedKeyOne, at)
	recordSeatKey(t, h.LedgerPath, billedSigV4Seat, billedSigV4Key, at)
	got := fingerprintsOf(listBilledAccounts(t, h))
	if want := billedKeyFingerprint(billedKeyOne); got[metered.GetId()] != want {
		t.Fatalf("inject account fingerprint = %q, want %q, the fingerprint of the key read",
			got[metered.GetId()], want)
	}
	if got[sigv4.GetId()] != "" {
		t.Fatalf("sigv4 account fingerprint = %q, want empty: a sigv4 seat has no key to fingerprint",
			got[sigv4.GetId()])
	}

	recordSeatKey(t, h.LedgerPath, billedMeteredSeat, billedKeyTwo, at+60)
	got = fingerprintsOf(listBilledAccounts(t, h))
	if want := billedKeyFingerprint(billedKeyTwo); got[metered.GetId()] != want {
		t.Fatalf("after the key rotated, fingerprint = %q, want %q", got[metered.GetId()], want)
	}
}

// fingerprintsOf returns the fingerprint of each account in accounts, keyed by id.
func fingerprintsOf(accounts []*orreryv1.Account) map[string]string {
	fingerprints := make(map[string]string, len(accounts))
	for _, account := range accounts {
		fingerprints[account.GetId()] = account.GetFingerprint()
	}
	return fingerprints
}

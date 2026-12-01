package server_test

import (
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// pinTestState is what serve answers of the accounts, the pins and the default account. The tests compare it before and
// after each refused write, which must leave it as it was.
type pinTestState struct {
	accounts       *orreryv1.AccountsListResponse
	pins           *orreryv1.PinsListResponse
	defaultAccount string
}

// readPinTestState reads the accounts and pins through h's clients and the default from h's store, and fails t unless
// each answers.
func readPinTestState(t *testing.T, h pinsTestHarness) pinTestState {
	t.Helper()
	accounts, err := h.Accounts.List(t.Context(), connect.NewRequest(&orreryv1.AccountsListRequest{}))
	if err != nil {
		t.Fatalf("Accounts.List: %v", err)
	}
	defaultAccount, err := h.Store.Default(t.Context())
	if err != nil {
		t.Fatalf("Default: %v", err)
	}
	return pinTestState{accounts: accounts.Msg, pins: listPinsOf(t, h), defaultAccount: defaultAccount}
}

// assertPinTestStateUnchanged fails t unless the accounts, pins and default of h are as before.
func assertPinTestStateUnchanged(t *testing.T, h pinsTestHarness, before pinTestState) {
	t.Helper()
	after := readPinTestState(t, h)
	if !proto.Equal(after.accounts, before.accounts) {
		t.Fatalf("accounts after refusal = %v, want unchanged %v", after.accounts, before.accounts)
	}
	if !proto.Equal(after.pins, before.pins) {
		t.Fatalf("pins after refusal = %v, want unchanged %v", after.pins, before.pins)
	}
	if after.defaultAccount != before.defaultAccount {
		t.Fatalf("default after refusal = %q, want unchanged %q", after.defaultAccount, before.defaultAccount)
	}
}

// setPinTestDefault sets the default account through h to account, which is the empty string for the caller's own
// login, and fails t unless serve accepts it.
func setPinTestDefault(t *testing.T, h pinsTestHarness, account string) {
	t.Helper()
	if _, err := h.Accounts.SetDefault(t.Context(), connect.NewRequest(&orreryv1.AccountsSetDefaultRequest{
		Account: account,
	})); err != nil {
		t.Fatalf("SetDefault %q: %v", account, err)
	}
}

func TestDefaultAccountSetAndClearThroughServe(t *testing.T) {
	t.Parallel()
	h := newPinsTestHarness(t)
	alpha := addPinTestAccount(t, h, "alpha")
	beta := addPinTestAccount(t, h, "beta")

	setPinTestDefault(t, h, alpha)
	if got, err := h.Store.Default(t.Context()); err != nil || got != alpha {
		t.Fatalf("Default after SetDefault alpha = %q, %v; want %q", got, err, alpha)
	}

	setPinTestDefault(t, h, beta)
	if got, err := h.Store.Default(t.Context()); err != nil || got != beta {
		t.Fatalf("Default after SetDefault beta = %q, %v; want %q", got, err, beta)
	}

	// '' clears the default to the caller's own login.
	setPinTestDefault(t, h, "")
	if got, err := h.Store.Default(t.Context()); err != nil || got != "" {
		t.Fatalf("Default after clearing = %q, %v; want the caller's own login, empty", got, err)
	}
}

func TestDefaultAccountRefusesUnknownThroughServe(t *testing.T) {
	t.Parallel()
	h := newPinsTestHarness(t)
	alpha := addPinTestAccount(t, h, "alpha")
	setPinTestDefault(t, h, alpha)
	before := readPinTestState(t, h)

	_, err := h.Accounts.SetDefault(t.Context(), connect.NewRequest(&orreryv1.AccountsSetDefaultRequest{
		Account: "acct-missing",
	}))
	assertConnectError(t, err, connect.CodeNotFound, "account: unknown id")
	assertPinTestStateUnchanged(t, h, before)
}

func TestDefaultAccountRemoveRefusesDefaultThroughServe(t *testing.T) {
	t.Parallel()
	h := newPinsTestHarness(t)
	alpha := addPinTestAccount(t, h, "alpha")
	setPinTestDefault(t, h, alpha)
	before := readPinTestState(t, h)

	_, err := h.Accounts.Remove(t.Context(), connect.NewRequest(&orreryv1.AccountsRemoveRequest{Id: alpha}))
	assertConnectError(t, err, connect.CodeFailedPrecondition,
		"account: is the default account. Unset or move the default first.")
	assertPinTestStateUnchanged(t, h, before)

	// Once the default is unset, the same account is removed.
	setPinTestDefault(t, h, "")
	if _, err = h.Accounts.Remove(t.Context(), connect.NewRequest(&orreryv1.AccountsRemoveRequest{
		Id: alpha,
	})); err != nil {
		t.Fatalf("Remove after unsetting the default: %v", err)
	}
	if got := readPinTestState(t, h).accounts.GetAccounts(); len(got) != 0 {
		t.Fatalf("accounts after removal = %v, want none", got)
	}
}

func TestDefaultAccountRemoveRefusesPinnedThroughServe(t *testing.T) {
	t.Parallel()
	h := newPinsTestHarness(t)
	alpha := addPinTestAccount(t, h, "alpha")
	beta := addPinTestAccount(t, h, "beta")
	const pinned = "/home/ada/work/acme"
	if _, err := h.Pins.Put(t.Context(), connect.NewRequest(&orreryv1.PinsPutRequest{
		Dir: pinned, Account: beta,
	})); err != nil {
		t.Fatalf("Put %s: %v", pinned, err)
	}
	before := readPinTestState(t, h)

	_, err := h.Accounts.Remove(t.Context(), connect.NewRequest(&orreryv1.AccountsRemoveRequest{Id: beta}))
	assertConnectError(t, err, connect.CodeFailedPrecondition,
		"account: is named by the pin on "+pinned+". Move or remove that pin first.")
	assertPinTestStateUnchanged(t, h, before)

	// An account that neither the default nor a pin names is removed.
	if _, err = h.Accounts.Remove(t.Context(), connect.NewRequest(&orreryv1.AccountsRemoveRequest{
		Id: alpha,
	})); err != nil {
		t.Fatalf("Remove of an unpinned account: %v", err)
	}
	if got := readPinTestState(t, h).accounts.GetAccounts(); len(got) != 1 || got[0].GetId() != beta {
		t.Fatalf("accounts after removing alpha = %v, want only beta", got)
	}
}

package ledger

import (
	"path/filepath"
	"testing"
)

// TestSessionAccountIsTheNewestRequestsAccount checks that SessionAccount names the account of the session's newest
// request, that a session with no request has none, and that an absent ledger file has none and no error.
func TestSessionAccountIsTheNewestRequestsAccount(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "ledger.db")
	reader := NewReader(path)
	if account, ok, err := reader.SessionAccount(t.Context(), "session-invented"); err != nil || ok || account != "" {
		t.Fatalf("SessionAccount with no ledger file = %q, %v, %v; want none and no error", account, ok, err)
	}
	l, err := Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() {
		if closeErr := l.Close(); closeErr != nil {
			t.Errorf("Close: %v", closeErr)
		}
	}()
	for _, start := range []struct {
		account string
		at      int64
	}{{"acct-earlier-invented", 1_800_000_000}, {"acct-newer-invented", 1_800_000_100}} {
		request := inventedStart()
		request.Account, request.StartedAt = start.account, start.at
		if _, err = l.Start(t.Context(), request); err != nil {
			t.Fatalf("Start: %v", err)
		}
	}

	account, ok, err := reader.SessionAccount(t.Context(), "session-invented")
	if err != nil || !ok || account != "acct-newer-invented" {
		t.Errorf("SessionAccount = %q, %v, %v; want the newer request's account", account, ok, err)
	}
	if account, ok, err = reader.SessionAccount(t.Context(), "session-other-invented"); err != nil || ok {
		t.Errorf("SessionAccount of a session with no request = %q, %v, %v; want none", account, ok, err)
	}
}

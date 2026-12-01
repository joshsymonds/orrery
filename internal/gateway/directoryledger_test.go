package gateway_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/joshsymonds/orrery/internal/gateway"
	"github.com/joshsymonds/orrery/internal/ledger"
)

// dirLedgerCaller and dirLedgerSession are the caller's account uuid and Claude session the directory ledger tests send
// in metadata.user_id. The account runs on no stored account, and the session is one no stored session carries.
const (
	dirLedgerCaller  = "example-directory-caller"
	dirLedgerSession = "example-directory-session"
)

// dirLedgerRow is the part of a request's ledger row the directory and account columns decide: the account the row
// names, the seat that served the request, the directory, the pin that held it and the account its directory resolved
// to. reason is the column failover sets later, which a Start leaves empty.
type dirLedgerRow struct {
	account, seat, directory, pinnedBy, resolvedAccount, reason string
}

// rowAccount is the account a row names: the Start's account, or the caller's account when the Start names none, as
// ledger.Start stores it.
func rowAccount(start ledger.Start) string {
	if start.Account != "" {
		return start.Account
	}

	return start.CallerAccount
}

// rowOf returns the directory and account part of the row a Start leaves.
func rowOf(start ledger.Start) dirLedgerRow {
	return dirLedgerRow{
		account:         rowAccount(start),
		seat:            start.Seat,
		directory:       start.Directory,
		pinnedBy:        start.PinnedBy,
		resolvedAccount: start.ResolvedAccount,
		reason:          start.Reason,
	}
}

// newDirLedgerGateway returns a loaded Gateway that serves dirAcctRegistry through routes, sends every upstream request
// to upstream and records each request to recorder. Its clock is synthetic, and its seats read their keys from the files
// the test writes, as newDirAcctGateway does.
func newDirLedgerGateway(
	t *testing.T,
	routes gateway.RoutesReader,
	upstream string,
	recorder gateway.Recorder,
) *gateway.Gateway {
	t.Helper()

	env := map[string]string{
		dirAcctBilledKeyEnv: writeKeyFile(t, dirAcctBilledKey+"\n"),
		dirAcctBravoKeyEnv:  writeKeyFile(t, dirAcctBravoKey+"\n"),
	}
	gw, err := gateway.New(gateway.Config{
		Routes:            routes,
		Ledger:            recorder,
		Clock:             newLedgerClock(),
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

// dirLedgerRequest returns a Messages request of body that presents the caller key, names the Claude session session
// when it is not empty, and pins the account pin with the X-Orrery-Account header from a loopback peer when pin is not
// empty.
func dirLedgerRequest(t *testing.T, body, session, pin string) *http.Request {
	t.Helper()

	req := newProxyRequest(t, http.MethodPost, "/v1/messages", body)
	req.Header.Set(patchbayKeyHeader, exampleCallerKey)
	if session != "" {
		req.Header.Set(dirAcctSessionHeader, session)
	}
	if pin != "" {
		req.Header.Set("X-Orrery-Account", pin)
		req.RemoteAddr = loopbackPeer
	}

	return req
}

func TestGatewayDirectoryLedgerRowRecordsAccountSeatAndDirectory(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		defaultAccount string
		session        string
		pin            string
		body           string
		want           dirLedgerRow
	}{
		{
			name:           "billed directory is served by its seat and recorded under the billed account",
			defaultAccount: dirAcctDefaultID,
			session:        dirAcctClientPane,
			body:           plainBody,
			want: dirLedgerRow{
				account: dirAcctBilledID, seat: dirAcctBilledSeat, directory: dirAcctClient,
				pinnedBy: dirAcctClients, resolvedAccount: dirAcctBilledID,
			},
		},
		{
			name:           "subscription directory records its account, the pin that holds it and its seat",
			defaultAccount: dirAcctDefaultID,
			session:        dirAcctAcmePane,
			body:           plainBody,
			want: dirLedgerRow{
				account: dirAcctWorkID, seat: "example-forward", directory: dirAcctAcme,
				pinnedBy: dirAcctWork, resolvedAccount: dirAcctWorkID,
			},
		},
		{
			name:           "directory no pin holds records the default account and no pin",
			defaultAccount: dirAcctDefaultID,
			session:        dirAcctPersonalPane,
			body:           plainBody,
			want: dirLedgerRow{
				account: dirAcctDefaultID, seat: "example-forward", directory: dirAcctPersonal,
				resolvedAccount: dirAcctDefaultID,
			},
		},
		{
			// The directory is one the work pin holds, so the pin that holds it exists and only the header pin keeps
			// pinned_by empty.
			name:           "header pin records the pinned account and no pin, though a pin holds its directory",
			defaultAccount: dirAcctDefaultID,
			session:        dirAcctAcmePane,
			pin:            dirAcctAcmeID,
			body:           plainBody,
			want: dirLedgerRow{
				account: dirAcctAcmeID, seat: "example-forward", directory: dirAcctAcme,
				resolvedAccount: dirAcctWorkID,
			},
		},
		{
			name:           "unknown directory records an empty directory",
			defaultAccount: dirAcctDefaultID,
			body:           plainBody,
			want: dirLedgerRow{
				account: dirAcctDefaultID, seat: "example-forward", resolvedAccount: dirAcctDefaultID,
			},
		},
		{
			name:           "caller's own login records the caller's account and no directory account",
			defaultAccount: "",
			body:           ledgerBody(t, "example-plain-model", claudeUserID(t, dirLedgerCaller, dirLedgerSession)),
			want: dirLedgerRow{
				account: dirLedgerCaller, seat: "example-forward",
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			fake := newFakeAnthropic(t, replyWith(t, http.StatusOK))
			recorder := &recordingLedger{}
			routes := &dirAcctStore{snapshot: dirAcctSnapshot(fake.url(), tc.defaultAccount)}
			gw := newDirLedgerGateway(t, routes, fake.url(), recorder)

			rec := httptest.NewRecorder()
			gw.ServeHTTP(rec, dirLedgerRequest(t, tc.body, tc.session, tc.pin))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d; want 200 (body %s)", rec.Code, rec.Body)
			}

			start, _ := requireOneStartAndFinish(t, recorder)
			if got := rowOf(start); got != tc.want {
				t.Errorf("ledger row = %+v; want %+v", got, tc.want)
			}
		})
	}
}

func TestGatewayDirectoryLedgerBilledAccountNotCreditedForOtherSeat(t *testing.T) {
	t.Parallel()

	fake := newFakeAnthropic(t, replyWith(t, http.StatusOK))
	recorder := &recordingLedger{}
	routes := &dirAcctStore{snapshot: dirAcctSnapshot(fake.url(), dirAcctDefaultID)}
	gw := newDirLedgerGateway(t, routes, fake.url(), recorder)

	// The request's model binds it to the inject seat example-bravo, not the billed account's seat, so the billed
	// account's directory does not make the billed account the one the row names. The caller's account names the row.
	body := ledgerBody(t, "model-bravo", claudeUserID(t, dirLedgerCaller, dirLedgerSession))
	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, dirLedgerRequest(t, body, dirAcctClientPane, ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; want 200 (body %s)", rec.Code, rec.Body)
	}

	start, _ := requireOneStartAndFinish(t, recorder)
	want := dirLedgerRow{
		account: dirLedgerCaller, seat: "example-bravo", directory: dirAcctClient,
		pinnedBy: dirAcctClients, resolvedAccount: dirAcctBilledID,
	}
	if got := rowOf(start); got != want {
		t.Errorf("ledger row = %+v; want %+v", got, want)
	}
}

func TestGatewayDirectoryLedgerInjectSeatRecordsCallerNotDirectoryAccount(t *testing.T) {
	t.Parallel()

	// The request's model binds it to the inject seat example-bravo, which sends its own key and no account's token, so
	// neither the subscription account a pin holds the directory for nor the default account names the row. The
	// caller's account names it, and the directory's account is still recorded as the one it resolved to.
	tests := []struct {
		name    string
		session string
		want    dirLedgerRow
	}{
		{
			name:    "directory a subscription pin holds",
			session: dirAcctAcmePane,
			want: dirLedgerRow{
				account: dirLedgerCaller, seat: "example-bravo", directory: dirAcctAcme,
				pinnedBy: dirAcctWork, resolvedAccount: dirAcctWorkID,
			},
		},
		{
			name:    "directory the default account serves",
			session: dirAcctPersonalPane,
			want: dirLedgerRow{
				account: dirLedgerCaller, seat: "example-bravo", directory: dirAcctPersonal,
				resolvedAccount: dirAcctDefaultID,
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			fake := newFakeAnthropic(t, replyWith(t, http.StatusOK))
			recorder := &recordingLedger{}
			routes := &dirAcctStore{snapshot: dirAcctSnapshot(fake.url(), dirAcctDefaultID)}
			gw := newDirLedgerGateway(t, routes, fake.url(), recorder)

			body := ledgerBody(t, "model-bravo", claudeUserID(t, dirLedgerCaller, dirLedgerSession))
			rec := httptest.NewRecorder()
			gw.ServeHTTP(rec, dirLedgerRequest(t, body, tc.session, ""))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d; want 200 (body %s)", rec.Code, rec.Body)
			}

			start, _ := requireOneStartAndFinish(t, recorder)
			if got := rowOf(start); got != tc.want {
				t.Errorf("ledger row = %+v; want %+v", got, tc.want)
			}
		})
	}
}

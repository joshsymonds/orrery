package gateway_test

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/ledger"
)

func TestUsageRetentionGateway(t *testing.T) {
	const prefix = "anthropic-ratelimit-unified-7d_oi-"
	seed := map[string]string{
		prefix + "utilization": "0.21",
		prefix + "reset":       "1800600000",
		prefix + "status":      "allowed",
	}
	malformed := map[string]string{prefix + "utilization": "not-a-number", prefix + "reset": "yesterday"}
	for _, tc := range []struct {
		name, account, model string
		code                 int
		headers              map[string]string
	}{
		{"ordinary malformed fields", ledgerContextAccount, ledgerModel, http.StatusOK, malformed},
		{"failed no headers blank carrier", ledgerContextAccount, "", http.StatusTooManyRequests, nil},
		{"loopback pinned probe omits quota", pinnedAccount, ledgerModel, http.StatusOK, nil},
		{"loopback pinned probe failed malformed", pinnedAccount, "", http.StatusBadGateway, malformed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "ledger.db")
			l, err := ledger.Open(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			routes := ledgerRoutesDefault(
				map[string]string{ledgerContextAccount: accountGrant, pinnedAccount: pinnedGrant},
			)
			send := func(at int64, code int, headers map[string]string) {
				t.Helper()
				body := ledgerUsageAnswer
				if tc.model == "" {
					body = upstreamReply
				}
				fake := newFakeAnthropic(t, ledgerAnswer(t, code, headers, body))
				clock := &ledgerClock{times: []time.Time{time.Unix(at, 0)}}
				gw := newLedgerGateway(t, routes, fake.url(), l, clock, discardLogger())
				payload := ledgerBody(t, ledgerRequested, "")
				req := newProxyRequest(t, http.MethodPost, "/v1/messages", payload)
				if tc.account == pinnedAccount {
					req = pinRequest(t, "/v1/messages", payload, pinnedAccount, loopbackPeer)
				}
				rec := httptest.NewRecorder()
				gw.ServeHTTP(rec, req)
				upstream := onlyRequest(t, fake)
				if rec.Code != code || upstream.header.Get("X-Orrery-Account") != "" {
					t.Fatalf("status=%d want %d, or pin forwarded", rec.Code, code)
				}
			}
			send(ledgerCompleted, http.StatusOK, seed)
			send(ledgerCompleted+10, tc.code, tc.headers)
			if err := l.Close(); err != nil {
				t.Fatal(err)
			}
			db, err := sql.Open("sqlite3", "file:"+path+"?mode=ro")
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := db.Close(); err != nil {
					t.Error(err)
				}
			}()
			var first, next, claims, dropped int64
			err = db.QueryRowContext(ctx, `SELECT l.request_id, r.id, count(c.claim), l.dropped
				FROM limit_readings l JOIN requests r ON r.account = l.account
				LEFT JOIN request_claims c ON c.request_id = r.id
				WHERE l.account = ? AND r.completed_at = ? AND r.resolved_model = ? GROUP BY r.id`,
				tc.account, ledgerCompleted+10, tc.model).Scan(&first, &next, &claims, &dropped)
			if err != nil || first != 1 || next != 2 || claims != 0 || dropped != 0 {
				t.Fatalf("source=%d next=%d claims=%d dropped=%d err=%v", first, next, claims, dropped, err)
			}
			got, err := ledger.NewReader(path).Readings(ctx)
			want := []ledger.Reading{{Account: tc.account, Claim: "7d_oi", Utilization: new(0.21),
				Reset: new(int64(1_800_600_000)), Observed: ledgerCompleted, Status: "allowed"}}
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("reopened readings = %+v, err=%v", got, err)
			}
			t.Logf(
				"HTTP %d request=%d claims=%d; sole %s 7d_oi=%.2f observed=%d reset=%d source=%d dropped=%d",
				tc.code,
				next,
				claims,
				got[0].Account,
				*got[0].Utilization,
				got[0].Observed,
				*got[0].Reset,
				first,
				dropped,
			)
		})
	}
}

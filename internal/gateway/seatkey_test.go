package gateway_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/gateway"
	"github.com/joshsymonds/orrery/internal/store"
)

// The seat key tests' rotated key is invented. The fingerprints are the first 12 hex characters of the SHA-256 of each
// invented key, computed outside the code under test, so a test checks what is recorded against the spec and not
// against the code. seatKeyReadAt is the unix second the fake clock answers with.
const (
	exampleRotatedKey          = "example-rotated-api-key"
	exampleInjectedFingerprint = "14f7f000cb0a"
	exampleRotatedFingerprint  = "7ea253bd2de6"
	seatKeyReadAt              = 1700000000
)

// seatKeyClock is the Clock of a seat key test. Every read answers seatKeyReadAt, so a test knows the second a
// fingerprint is recorded at, and no test waits on the wall clock.
type seatKeyClock struct{}

// Now returns seatKeyReadAt as a time.
func (seatKeyClock) Now() time.Time {
	return time.Unix(seatKeyReadAt, 0)
}

// After returns a channel that never fires, since a seat key test waits on no timer.
func (seatKeyClock) After(time.Duration) <-chan time.Time {
	return make(chan time.Time)
}

// seatKeyWrite is one RecordSeatKey a seatKeyLedger was given.
type seatKeyWrite struct {
	seat        string
	fingerprint string
	at          int64
}

// seatKeyLedger is a Recorder that keeps every seat key it is given. Each RecordSeatKey answers with err when it is
// set, so a test can make the write fail.
type seatKeyLedger struct {
	fakeRecorder
	mu     sync.Mutex
	writes []seatKeyWrite
	err    error
}

// RecordSeatKey keeps the write and answers with err.
func (l *seatKeyLedger) RecordSeatKey(_ context.Context, seat, fingerprint string, at int64) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.writes = append(l.writes, seatKeyWrite{seat: seat, fingerprint: fingerprint, at: at})

	return l.err
}

// seatKeyWrites returns the seat key writes the ledger has been given, in order.
func (l *seatKeyLedger) seatKeyWrites() []seatKeyWrite {
	l.mu.Lock()
	defer l.mu.Unlock()

	return slices.Clone(l.writes)
}

// newSeatKeyGateway returns a loaded Gateway that serves callerKeyRegistry, whose inject seat bravo reads its key from
// keyFile, records its seat keys in recorder, reads its time from seatKeyClock, and logs to logs.
func newSeatKeyGateway(
	t *testing.T,
	upstream, keyFile string,
	recorder *seatKeyLedger,
	logs *bytes.Buffer,
) *gateway.Gateway {
	t.Helper()

	env := map[string]string{exampleBravoKeyEnv: keyFile}
	gw, err := gateway.New(gateway.Config{
		Routes:            fakeRoutes{snapshot: store.RoutesSnapshot{Routes: callerKeyRegistry(upstream)}},
		Ledger:            recorder,
		Clock:             seatKeyClock{},
		AnthropicUpstream: upstream,
		Logger:            slog.New(slog.NewTextHandler(logs, nil)),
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

// postInject sends one inject request through gw, presenting the caller key, and returns what it answered.
func postInject(t *testing.T, gw *gateway.Gateway) *httptest.ResponseRecorder {
	t.Helper()

	return postWithHeaders(t, gw, injectBody, map[string]string{patchbayKeyHeader: exampleCallerKey})
}

func TestGatewaySeatKeyRecordedFingerprintOnInject(t *testing.T) {
	t.Parallel()

	fake := newFakeAnthropic(t, replyWith(t, http.StatusOK))
	recorder := &seatKeyLedger{}
	logs := &bytes.Buffer{}
	gw := newSeatKeyGateway(t, fake.url(), writeKeyFile(t, exampleInjectedKey+"\n"), recorder, logs)

	rec := postInject(t, gw)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; want 200 for an inject request that presents the caller key", rec.Code)
	}

	want := []seatKeyWrite{{seat: "bravo", fingerprint: exampleInjectedFingerprint, at: seatKeyReadAt}}
	if got := recorder.seatKeyWrites(); !slices.Equal(got, want) {
		t.Errorf("seat key writes = %+v; want %+v", got, want)
	}
	if strings.Contains(logs.String(), exampleInjectedKey) {
		t.Errorf("gateway log carries the injected key: %q", logs.String())
	}
}

func TestGatewaySeatKeyRecordedSteadyKeyOnce(t *testing.T) {
	t.Parallel()

	fake := newFakeAnthropic(t, replyWith(t, http.StatusOK))
	recorder := &seatKeyLedger{}
	gw := newSeatKeyGateway(t, fake.url(), writeKeyFile(t, exampleInjectedKey+"\n"), recorder, &bytes.Buffer{})

	for range 2 {
		if rec := postInject(t, gw); rec.Code != http.StatusOK {
			t.Fatalf("status = %d; want 200 for an inject request that presents the caller key", rec.Code)
		}
	}

	want := []seatKeyWrite{{seat: "bravo", fingerprint: exampleInjectedFingerprint, at: seatKeyReadAt}}
	if got := recorder.seatKeyWrites(); !slices.Equal(got, want) {
		t.Errorf("seat key writes after two requests with one key = %+v; want %+v", got, want)
	}
}

func TestGatewaySeatKeyRecordedRotatedKeyRecordsNewFingerprint(t *testing.T) {
	t.Parallel()

	fake := newFakeAnthropic(t, replyWith(t, http.StatusOK))
	recorder := &seatKeyLedger{}
	keyFile := writeKeyFile(t, exampleInjectedKey+"\n")
	gw := newSeatKeyGateway(t, fake.url(), keyFile, recorder, &bytes.Buffer{})

	if rec := postInject(t, gw); rec.Code != http.StatusOK {
		t.Fatalf("status = %d; want 200 before the key is rotated", rec.Code)
	}
	if err := os.WriteFile(keyFile, []byte(exampleRotatedKey+"\n"), 0o600); err != nil {
		t.Fatalf("rotate the key file: %v", err)
	}
	if rec := postInject(t, gw); rec.Code != http.StatusOK {
		t.Fatalf("status = %d; want 200 after the key is rotated", rec.Code)
	}

	want := []seatKeyWrite{
		{seat: "bravo", fingerprint: exampleInjectedFingerprint, at: seatKeyReadAt},
		{seat: "bravo", fingerprint: exampleRotatedFingerprint, at: seatKeyReadAt},
	}
	if got := recorder.seatKeyWrites(); !slices.Equal(got, want) {
		t.Errorf("seat key writes across a rotation = %+v; want %+v", got, want)
	}
}

func TestGatewaySeatKeyRecordedFailureDoesNotFailRequest(t *testing.T) {
	t.Parallel()

	fake := newFakeAnthropic(t, replyWith(t, http.StatusOK))
	recorder := &seatKeyLedger{err: errors.New("example ledger write failure")}
	logs := &bytes.Buffer{}
	gw := newSeatKeyGateway(t, fake.url(), writeKeyFile(t, exampleInjectedKey+"\n"), recorder, logs)

	rec := postInject(t, gw)
	if rec.Code != http.StatusOK || rec.Body.String() != upstreamReply {
		t.Errorf("caller got %d %q; want the upstream's 200 and body when the seat key write fails",
			rec.Code, rec.Body.String())
	}
	if got := onlyRequest(t, fake); got.header.Get("Authorization") != "Bearer "+exampleInjectedKey {
		t.Errorf("upstream Authorization = %q; want the seat's injected key", got.header.Get("Authorization"))
	}
	if !strings.Contains(logs.String(), "level=WARN") ||
		!strings.Contains(logs.String(), "example ledger write failure") {
		t.Errorf("gateway log = %q; want a warn carrying the failed write", logs.String())
	}
	if strings.Contains(logs.String(), exampleInjectedKey) {
		t.Errorf("gateway log carries the injected key: %q", logs.String())
	}
}

func TestGatewaySeatKeyRecordedFailureRecordedAgain(t *testing.T) {
	t.Parallel()

	fake := newFakeAnthropic(t, replyWith(t, http.StatusOK))
	recorder := &seatKeyLedger{err: errors.New("example ledger write failure")}
	gw := newSeatKeyGateway(t, fake.url(), writeKeyFile(t, exampleInjectedKey+"\n"), recorder, &bytes.Buffer{})

	if rec := postInject(t, gw); rec.Code != http.StatusOK {
		t.Fatalf("status = %d; want 200 while the seat key write fails", rec.Code)
	}
	recorder.err = nil
	if rec := postInject(t, gw); rec.Code != http.StatusOK {
		t.Fatalf("status = %d; want 200 once the seat key write succeeds", rec.Code)
	}

	want := []seatKeyWrite{
		{seat: "bravo", fingerprint: exampleInjectedFingerprint, at: seatKeyReadAt},
		{seat: "bravo", fingerprint: exampleInjectedFingerprint, at: seatKeyReadAt},
	}
	if got := recorder.seatKeyWrites(); !slices.Equal(got, want) {
		t.Errorf("seat key writes = %+v; want the failed write retried on the next request %+v", got, want)
	}
}

func TestGatewaySeatKeyRecordedUnreadableKeyNotRecorded(t *testing.T) {
	t.Parallel()

	fake := newFakeAnthropic(t, replyWith(t, http.StatusOK))
	recorder := &seatKeyLedger{}
	missing := filepath.Join(t.TempDir(), "missing")
	gw := newSeatKeyGateway(t, fake.url(), missing, recorder, &bytes.Buffer{})

	rec := postInject(t, gw)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d; want 500 when the seat's key file is missing", rec.Code)
	}
	if got := recorder.seatKeyWrites(); len(got) != 0 {
		t.Errorf("seat key writes = %+v; want none when no key was read", got)
	}
	requireNoUpstream(t, fake)
}

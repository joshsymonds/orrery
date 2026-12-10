package cli_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/cli"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
	"github.com/joshsymonds/orrery/internal/tmuxctl"
)

// The login the test's serve admits, and the session the store holds. The session is stopped, so a watch of it ends.
const (
	cliURLLogin   = "user@example.test"
	cliURLSession = "orrery-url-device"
)

// noDevices is a DeviceLookup that holds no device: every device a call names is unregistered.
type noDevices struct{}

// Device returns an error that matches store.ErrDeviceNotFound for every id.
func (noDevices) Device(_ context.Context, id string) (store.Device, error) {
	return store.Device{}, fmt.Errorf("device %s: %w", id, store.ErrDeviceNotFound)
}

// cliURLEngine is the engine a serve's Control.Say forwards to. Say records the session and the text it receives.
type cliURLEngine struct {
	enginev1connect.UnimplementedEngineHandler
	mu   sync.Mutex
	said []string
}

// Say records the session and the text of req.
func (e *cliURLEngine) Say(
	_ context.Context,
	req *connect.Request[enginev1.SayRequest],
) (*connect.Response[enginev1.SayResponse], error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.said = append(e.said, req.Msg.GetId()+" "+req.Msg.GetText())
	return connect.NewResponse(&enginev1.SayResponse{}), nil
}

// received returns what the engine has been told, one line each.
func (e *cliURLEngine) received() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return strings.Join(e.said, "\n")
}

// cliURLResult is what the CLI's calls against one serve answered: the events, the watch's lines and the usage tables,
// what the engine was told, and the error each call returned, or "" for none.
type cliURLResult struct {
	events, watch, usage, said            string
	eventsErr, sayErr, watchErr, usageErr string
}

// seedCLIURLStore creates a store holding the stopped session cliURLSession, and returns its path.
func seedCLIURLStore(t *testing.T) string {
	t.Helper()
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, dbPath)
	writer, err := store.Open(ctx, dbPath, storetest.NoSync())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := writer.Close(); err != nil {
			t.Errorf("Close store: %v", err)
		}
	})
	op := store.EngineAdd{ID: cliURLSession, Dir: "/synthetic/dir", State: "stopped"}
	if err := writer.ApplyEngine(ctx, []store.EngineOp{op}, time.Unix(1_700_000_000, 0)); err != nil {
		t.Fatalf("ApplyEngine: %v", err)
	}
	return dbPath
}

// errString returns the message of err, or "" when err is nil.
func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// runCLIURLCalls serves the guarded handler of a serve whose Devices is devices, and runs `orrery events --url`,
// `orrery session --url` with say and watch, and `orrery usage --url` against it. The serve's ledger is absent, so the
// usage reads empty. The serve's login is set the way Tailscale serve sets it.
func runCLIURLCalls(t *testing.T, devices server.DeviceLookup) cliURLResult {
	t.Helper()
	engine := &cliURLEngine{}
	engineMux := http.NewServeMux()
	path, engineHandler := enginev1connect.NewEngineHandler(engine)
	engineMux.Handle(path, engineHandler)
	engineSrv := httptest.NewServer(engineMux)
	t.Cleanup(engineSrv.Close)

	tmux, err := tmuxctl.New(tmuxctl.Server{Name: "orrery-cli-url-unstarted"})
	if err != nil {
		t.Fatalf("tmuxctl.New: %v", err)
	}
	pushStore, err := push.NewStore(filepath.Join(t.TempDir(), "push.json"), []string{"push.example.test"})
	if err != nil {
		t.Fatalf("push.NewStore: %v", err)
	}
	handler, err := server.New(server.Config{
		Logins:   []string{cliURLLogin},
		Tmux:     tmux,
		Push:     pushStore,
		Sessions: store.NewReader(seedCLIURLStore(t)),
		Engine:   enginev1connect.NewEngineClient(http.DefaultClient, engineSrv.URL),
		Ledger:   ledger.NewReader(filepath.Join(t.TempDir(), "absent-ledger.db")),
		Devices:  devices,
	})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set(server.HeaderLogin, cliURLLogin)
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(front.Close)

	ctx := t.Context()
	socket := filepath.Join(t.TempDir(), "sessions.sock")
	var events, say, watch, usage strings.Builder
	var res cliURLResult
	res.eventsErr = errString(cli.Events(ctx, []string{"--url", front.URL, "--after", "0"}, &events))
	res.sayErr = errString(cli.Session(ctx, socket,
		[]string{"--url", front.URL, "say", cliURLSession, "hello"}, &say, nil))
	res.watchErr = errString(cli.Session(ctx, socket,
		[]string{"--url", front.URL, "watch", cliURLSession}, &watch, nil))
	res.usageErr = errString(cli.Usage(ctx, []string{"--url", front.URL}, &usage,
		func() time.Time { return time.Unix(1_700_000_000, 0) }))
	res.events, res.watch, res.usage, res.said = events.String(), watch.String(), usage.String(), engine.received()
	return res
}

// TestCLIURLCallsServed runs `orrery events --url`, `orrery session --url` with say and watch, and `orrery usage
// --url` against a serve whose Devices holds no device. The CLI names no device, so each call is answered as it is with
// Devices unset: the events and the watch write their lines, say reaches the engine, and the usage writes its tables.
func TestCLIURLCallsServed(t *testing.T) {
	t.Parallel()
	unset := runCLIURLCalls(t, nil)
	if unset.eventsErr != "" || unset.sayErr != "" || unset.watchErr != "" || unset.usageErr != "" {
		t.Fatalf("with Devices unset the calls failed: %+v", unset)
	}
	if unset.events == "" || unset.watch == "" || unset.said != cliURLSession+" hello" ||
		!strings.Contains(unset.usage, "REQUESTS") {
		t.Fatalf("with Devices unset the calls answered events %q, watch %q, said %q, usage %q; want the events, the "+
			"watch, the say and the usage tables", unset.events, unset.watch, unset.said, unset.usage)
	}

	set := runCLIURLCalls(t, noDevices{})
	if set != unset {
		t.Fatalf("with Devices set the calls answered %+v, want what they answer with Devices unset: %+v", set, unset)
	}
}

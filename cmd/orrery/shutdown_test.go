package main

import (
	"context"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/tmuxctl"
)

type drainServer struct {
	url    string
	stop   context.CancelFunc
	done   <-chan error
	driver *clock.Driver
}

func startDrainServer(t *testing.T, handler http.Handler, shutdown chan struct{}) drainServer {
	t.Helper()
	driver, err := clock.NewDriver(t.TempDir(), time.Unix(1_800_000_000, 0))
	if err != nil {
		t.Fatal(err)
	}
	c, err := clock.OpenDriven(driver.Path())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := c.Close(); err != nil {
			t.Error(err)
		}
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		defer close(done)
		done <- serveUntilDone(ctx, ln, handler, shutdown, c)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return drainServer{url: "http://" + ln.Addr().String(), stop: cancel, done: done, driver: driver}
}

func startRelayServer(t *testing.T, backend *httptest.Server) (drainServer, *http.Client) {
	t.Helper()
	tmux, err := tmuxctl.New(tmuxctl.Server{Name: "shutdown-test"})
	if err != nil {
		t.Fatal(err)
	}
	pushStore, err := push.NewStore(filepath.Join(t.TempDir(), "push.json"), []string{push.DefaultPushHost})
	if err != nil {
		t.Fatal(err)
	}
	shutdown := make(chan struct{})
	handler, err := server.New(server.Config{
		Logins: []string{serveTestLogin}, Tmux: tmux, Push: pushStore, Shutdown: shutdown,
		InboxCommands: enginev1connect.NewInboxClient(backend.Client(), backend.URL),
		Hosts:         []string{"remote"}, Fleet: fleetv1connect.NewHostsClient(backend.Client(), backend.URL),
	})
	if err != nil {
		t.Fatal(err)
	}
	return startDrainServer(
		t,
		handler,
		shutdown,
	), &http.Client{
		Transport: serveLoginTransport{base: http.DefaultTransport},
	}
}

func TestShutdownPaneBeforeUpstreamHeaders(t *testing.T) {
	entered, ended := make(chan struct{}), make(chan struct{})
	backend := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		close(entered)
		<-r.Context().Done()
		close(ended)
	}))
	t.Cleanup(backend.Close)
	srv, client := startRelayServer(t, backend)
	panes := orreryv1connect.NewPanesClient(client, srv.url)
	result := make(chan error, 1)
	go func() {
		req := connect.NewRequest(&v1.WatchConversationRequest{Host: "remote"})
		stream, err := panes.WatchConversation(t.Context(), req)
		if err == nil {
			if stream.Receive() {
				t.Error("unexpected delta")
			}
			err = stream.Err()
		}
		result <- err
	}()
	select {
	case <-entered:
	case err := <-result:
		t.Fatalf("Watch ended before admission: %v", err)
	}
	srv.stop()
	if err := <-srv.done; err != nil {
		t.Fatal(err)
	}
	if err := <-result; connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("Watch ended with %v", err)
	}
	<-ended
}

func TestShutdownInboxTake(t *testing.T) {
	for _, first := range []bool{false, true} {
		name := "before_first_item"
		if first {
			name = "between_items"
		}
		t.Run(name, func(t *testing.T) {
			entered, ended := make(chan struct{}), make(chan struct{})
			parts := clientinbox.NewHandlers()
			parts.SetTake(func(ctx context.Context, caller clientinbox.Caller, req *v1.InboxTakeRequest,
				send func(*v1.InboxTakeResponse) error,
			) error {
				defer close(ended)
				if caller.Device != serveTestDevice || req.GetAfter() != 41 {
					t.Errorf("wrong device or cursor: %s/%d", caller.Device, req.GetAfter())
				}
				close(entered)
				if first {
					if err := send(&v1.InboxTakeResponse{Seq: 42}); err != nil {
						return err
					}
				}
				<-ctx.Done()
				return nil
			})
			_, engine := enginev1connect.NewInboxHandler(parts.Sessions())
			backend := httptest.NewServer(engine)
			t.Cleanup(backend.Close)
			srv, client := startRelayServer(t, backend)
			inbox := orreryv1connect.NewInboxClient(client, srv.url)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			received, result := make(chan int64, 2), make(chan error, 1)
			go func() {
				stream, takeErr := inbox.Take(ctx, connect.NewRequest(&v1.InboxTakeRequest{After: 41}))
				if takeErr != nil {
					result <- takeErr
					return
				}
				for stream.Receive() {
					received <- stream.Msg().GetSeq()
				}
				result <- stream.Err()
			}()
			select {
			case <-entered:
			case early := <-result:
				t.Fatalf("Take ended before admission: %v", early)
			}
			if first {
				select {
				case seq := <-received:
					if seq != 42 {
						t.Fatalf("got seq %d, want 42", seq)
					}
				case early := <-result:
					t.Fatalf("Take ended before item: %v", early)
				}
			}
			srv.stop()
			if serveErr := <-srv.done; serveErr != nil {
				t.Fatal(serveErr)
			}
			if takeErr := <-result; connect.CodeOf(takeErr) != connect.CodeUnavailable || len(received) != 0 {
				t.Fatalf("Take ended with %v and %d extra items", takeErr, len(received))
			}
			<-ended
			cursor := int64(41)
			if first {
				cursor = 42
			}
			checkInboxResume(t, backend, parts, cursor)
		})
	}
}

// Restart only the public server. The device must receive precisely the next item from the same engine.
func checkInboxResume(t *testing.T, backend *httptest.Server, parts *clientinbox.Handlers, cursor int64) {
	t.Helper()
	parts.SetTake(func(_ context.Context, caller clientinbox.Caller, req *v1.InboxTakeRequest,
		send func(*v1.InboxTakeResponse) error,
	) error {
		if caller.Device != serveTestDevice || req.GetAfter() != cursor {
			t.Errorf("resume device/cursor = %s/%d, want %s/%d", caller.Device, req.GetAfter(), serveTestDevice, cursor)
		}
		return send(&v1.InboxTakeResponse{Seq: req.GetAfter() + 1})
	})
	srv, client := startRelayServer(t, backend)
	inbox := orreryv1connect.NewInboxClient(client, srv.url)
	stream, err := inbox.Take(t.Context(), connect.NewRequest(&v1.InboxTakeRequest{After: cursor}))
	if err != nil {
		t.Fatal(err)
	}
	if !stream.Receive() || stream.Msg().GetSeq() != cursor+1 || stream.Receive() || stream.Err() != nil {
		t.Fatalf("expected only item %d on resume, got %v, %v", cursor+1, stream.Msg(), stream.Err())
	}
	srv.stop()
	if serveErr := <-srv.done; serveErr != nil {
		t.Fatal(serveErr)
	}
}

func TestGatewayShutdownActiveStream(t *testing.T) {
	ended := make(chan struct{})
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(ended)
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		const start = `data: {"type":"message_start","message":{"model":"synthetic-model","usage":{"input_tokens":17}}}`
		_, _ = io.WriteString(w, start+"\n\n")
		if flushErr := http.NewResponseController(w).Flush(); flushErr != nil {
			t.Error(flushErr)
		}
		<-r.Context().Done()
	}))
	t.Cleanup(backend.Close)
	getenv, path := gatewayTestEnv(t, backend.URL)
	gw, closeGateway, err := openGateway(t.Context(), io.Discard, getenv, 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := closeGateway(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	srv := startDrainServer(t, gw.Handler(), nil)
	body := strings.Replace(gatewayTestMessages, "{", `{"stream":true,`, 1)
	req, err := http.NewRequestWithContext(
		t.Context(),
		http.MethodPost,
		srv.url+"/v1/messages",
		strings.NewReader(body),
	)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Patchbay-Key", gatewayTestCallerKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("proxy status: %s", resp.Status)
	}
	queued := startGatewayPost(t, strings.TrimPrefix(srv.url, "http://"))
	srv.stop()
	if waitErr := srv.driver.AwaitWaitOf(t.Context(), requestDrainTime); waitErr != nil {
		t.Fatal(waitErr)
	}
	if advanceErr := srv.driver.Advance(requestDrainTime); advanceErr != nil {
		t.Fatal(advanceErr)
	}
	if serveErr := <-srv.done; serveErr != nil {
		t.Fatal(serveErr)
	}
	if got := <-queued; got.err == nil {
		t.Fatalf("queued request received an answer during forced shutdown: %+v", got)
	}
	<-ended
	data, readErr := io.ReadAll(resp.Body)
	if !errors.Is(readErr, io.ErrUnexpectedEOF) || !strings.Contains(string(data), "message_start") {
		t.Fatalf("partial stream looked complete or lost data: %q, %v", data, readErr)
	}
	totals, err := ledger.NewReader(ledger.Path(path)).ModelSessionTotals(t.Context(), 0, math.MaxInt64)
	if err != nil || len(totals) != 1 || totals[0].Requests != 1 || totals[0].InputTokens != 17 {
		t.Fatalf("finalized requests = %+v, %v", totals, err)
	}
}

func TestShutdownDrainsOrdinaryRequest(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	srv := startDrainServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-release:
			_, _ = io.WriteString(w, "complete")
		case <-r.Context().Done():
			t.Error("request canceled before the drain ended")
		}
	}), nil)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.url, nil)
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan string, 1)
	go func() {
		resp, callErr := http.DefaultClient.Do(req)
		if callErr != nil {
			result <- callErr.Error()
			return
		}
		defer resp.Body.Close()
		body, readErr := io.ReadAll(resp.Body)
		if readErr != nil {
			t.Error(readErr)
		}
		result <- string(body)
	}()
	select {
	case <-started:
	case early := <-result:
		t.Fatalf("call ended early: %s", early)
	}
	srv.stop()
	if waitErr := srv.driver.AwaitWaitOf(t.Context(), requestDrainTime); waitErr != nil {
		t.Fatal(waitErr)
	}
	close(release)
	if got := <-result; got != "complete" {
		t.Fatalf("got %q, want complete", got)
	}
	if serveErr := <-srv.done; serveErr != nil {
		t.Fatal(serveErr)
	}
}

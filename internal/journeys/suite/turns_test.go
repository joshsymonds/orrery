package suite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/journeys"

	"github.com/joshsymonds/orrery/internal/childproc"
	"github.com/joshsymonds/orrery/internal/journeys/accounting"
	"github.com/joshsymonds/orrery/internal/journeys/peer"
)

// The script runs in the supervisor. Its actions run in the peer with the
// actual holder's caller, environment, cwd and tool permissions. No published
// event contains the private request, command arguments or reply.
type script func(context.Context, *turn) (string, error)

type request struct {
	peer.Request
	Host    string
	Caller  string
	Start   bool
	Attempt string
}

type turn struct {
	beforeJudgment func() error
	onRead         func([]byte, []byte)
	meter          bool
	Structured     json.RawMessage
	Calls          []peer.ToolCall
	// Hold leaves the turn unanswered in its peer (see peer.Reply.Hold).
	Hold      bool
	afterHold func()
	rec       journeys.Recorder
	role      string
	request
	send *json.Encoder
	read *json.Decoder
}

type action struct {
	Refusal bool
	Meter   bool
	Argv    []string
	Input   []byte
	Reply   *peer.Reply
}

type effect struct {
	Started bool
	Output  []byte
	Failed  bool
}

func (t *turn) run(argv ...string) ([]byte, error) {
	return t.call(nil, argv...)
}

func (t *turn) call(input []byte, argv ...string) ([]byte, error) {
	return t.invoke(false, input, argv...)
}

// Only refusal checks consume the private error stream. It stays inside the world.
func (t *turn) withRefusal(input []byte, argv ...string) ([]byte, error) {
	return t.invoke(true, input, argv...)
}

func (t *turn) invoke(refusal bool, input []byte, argv ...string) ([]byte, error) {
	if err := t.send.Encode(action{Argv: argv, Input: input, Refusal: refusal}); err != nil {
		return nil, err
	}
	var result effect
	if err := t.read.Decode(&result); err != nil {
		return nil, err
	}
	if result.Started {
		finish := t.command(argv)
		result = effect{}
		if err := t.read.Decode(&result); err != nil {
			return nil, err
		}
		finish(result.Failed, len(result.Output))
	}
	if result.Failed {
		return result.Output, errors.New("peer command failed")
	}
	if t.onRead != nil && len(argv) == 3 && argv[2] == "proof_get" {
		t.onRead(input, result.Output)
	}
	return result.Output, nil
}

func dispatch(ctx context.Context, c net.Conn, play script) error {
	t := turn{send: json.NewEncoder(c), read: json.NewDecoder(c)}
	if err := t.read.Decode(&t.request); err != nil {
		return err
	}
	text, err := play(ctx, &t)
	err = errors.Join(
		err,
		t.send.Encode(
			action{
				Meter: t.meter,
				Reply: &peer.Reply{
					Text: text, Fail: err != nil, Hold: t.Hold, Structured: t.Structured, Calls: t.Calls,
				},
			},
		),
	)
	if err == nil && t.Hold && t.afterHold != nil {
		t.afterHold()
	}
	return err
}

const socket = "/work/peer.sock"

// attemptOf is the attempt identity of the peer process with process id pid, the one every event of its turns and the
// history pages it answers carry.
func attemptOf(pid int) string {
	return "process-" + strconv.Itoa(pid)
}

func respond(ctx context.Context, p peer.Request) (peer.Reply, error) {
	var d net.Dialer
	c, err := d.DialContext(ctx, "unix", socket)
	if err != nil {
		return peer.Reply{}, err
	}
	defer c.Close()
	return exchange(ctx, c, p, os.Getenv("ORRERY_SESSION"))
}

func exchange(ctx context.Context, c net.Conn, p peer.Request, caller string) (peer.Reply, error) {
	host, err := os.Hostname()
	if err != nil {
		return peer.Reply{}, err
	}
	switch host {
	case "worker-a", "worker-b":
	default:
		host = "controller"
	}
	send, read := json.NewEncoder(c), json.NewDecoder(c)
	// The launch's settings stay in the peer, like its base URL: no script reads them, and they carry the route.
	public := p
	public.Args = withoutSettings(p.Args)
	if err := send.Encode(
		request{
			Request: public,
			Host:    host, Caller: caller,
			Start:   p.Session == "" && p.Prompt == "",
			Attempt: attemptOf(os.Getpid()),
		},
	); err != nil {
		return peer.Reply{}, err
	}
	for {
		var next action
		if err := read.Decode(&next); err != nil {
			return peer.Reply{}, err
		}
		if next.Reply != nil {
			// Consume the complete frame, including trailing whitespace, before
			// closing the connection. A second reply is a protocol violation.
			if err := read.Decode(&next); !errors.Is(err, io.EOF) {
				return peer.Reply{}, errors.New("extra data after final peer reply")
			}
			// A metered turn's usage goes where the launch routed it. The base URL never crosses the socket, since a
			// Request's encoding omits it, so only the peer knows it.
			if next.Meter {
				if err := accounting.Send(
					ctx, p.BaseURL, p.Session, p.Model, len(p.Prompt), len(next.Reply.Text),
				); err != nil {
					return peer.Reply{}, err
				}
			}
			return *next.Reply, nil
		}
		if len(next.Argv) == 0 {
			return peer.Reply{}, errors.New("missing action")
		}
		cmd := exec.CommandContext(ctx, next.Argv[0], next.Argv[1:]...)
		var buf, diagnostic bytes.Buffer
		if next.Refusal {
			cmd.Stderr = &diagnostic
		}
		cmd.Stdout = &buf
		cmd.Stdin = bytes.NewReader(next.Input)
		done, err := childproc.Start(cmd)
		if err == nil {
			if sendErr := send.Encode(effect{Started: true}); sendErr != nil {
				return peer.Reply{}, sendErr
			}
			err = <-done
		}
		output := buf.Bytes()
		if err != nil && next.Refusal {
			output = diagnostic.Bytes()
		}
		if err := send.Encode(effect{Output: output, Failed: err != nil}); err != nil {
			return peer.Reply{}, err
		}
	}
}

// withoutSettings returns args without each --settings flag and its value.
func withoutSettings(args []string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		if args[i] == "--settings" {
			i++
			continue
		}
		out = append(out, args[i])
	}
	return out
}

type actors struct {
	cancel context.CancelFunc
	done   chan error
}

func listen(ctx context.Context, play script) (*actors, error) {
	ln, err := net.Listen("unix", socket)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	a := &actors{cancel, make(chan error, 1)}
	context.AfterFunc(ctx, func() { ln.Close() })
	go func() {
		var wg sync.WaitGroup
		var failure error
		var once sync.Once
		for {
			c, err := ln.Accept()
			if err != nil {
				wg.Wait()
				if !errors.Is(err, net.ErrClosed) {
					failure = errors.Join(failure, err)
				}
				a.done <- failure
				return
			}
			wg.Go(func() {
				defer c.Close()
				stop := context.AfterFunc(ctx, func() { c.Close() })
				defer stop()
				if err := dispatch(ctx, c, play); err != nil {
					once.Do(func() { failure = err })
				}
			})
		}
	}()
	return a, nil
}

func (a *actors) close() error {
	a.cancel()
	return <-a.done
}

// A script that holds its turn reaches the peer as a held reply with nothing to answer, and the turn carries the
// attempt of the peer's own process.
func TestTurnCarriesAHoldToThePeer(t *testing.T) {
	t.Parallel()
	client, server := net.Pipe()
	done := make(chan peer.Reply, 1)
	go func() {
		reply, err := exchange(t.Context(), client, peer.Request{Prompt: "hold this"}, "session")
		if err != nil {
			t.Error(err)
		}
		done <- reply
	}()
	err := dispatch(t.Context(), server, func(_ context.Context, turn *turn) (string, error) {
		if turn.Prompt != "hold this" || turn.Attempt != attemptOf(os.Getpid()) {
			t.Errorf("turn %q in %s, want the prompt in %s", turn.Prompt, turn.Attempt, attemptOf(os.Getpid()))
		}
		turn.Hold = true
		return "", nil
	})
	server.Close()
	reply := <-done
	client.Close()
	if err != nil {
		t.Fatal(err)
	}
	if !reply.Hold || reply.Fail || reply.Text != "" {
		t.Fatalf("reply %+v, want a held reply with nothing to answer", reply)
	}
}

func TestTurnSeesRefusalOnlyWhenRequested(t *testing.T) {
	t.Parallel()
	client, server := net.Pipe()
	done := make(chan error, 1)
	go func() {
		_, err := exchange(t.Context(), client, peer.Request{Prompt: "judge"}, "session")
		done <- err
	}()
	err := dispatch(t.Context(), server, func(_ context.Context, tr *turn) (string, error) {
		const failure = "printf partial; printf refusal >&2; exit 1"
		if out, err := tr.run("sh", "-c", failure); err == nil || string(out) != "partial" {
			t.Error("ordinary command lost stdout or exposed stderr")
		}
		if out, err := tr.withRefusal(nil, "sh", "-c", failure); err == nil || string(out) != "refusal" {
			t.Error("missing actual refusal")
		}
		if out, err := tr.withRefusal(
			nil,
			"sh",
			"-c",
			"printf ok; printf diagnostic >&2",
		); err != nil ||
			string(out) != "ok" {
			t.Error("successful call lost stdout or exposed stderr")
		}
		return "", nil
	})
	server.Close()
	if e := errors.Join(err, <-done); e != nil {
		t.Fatal(e)
	}
	client.Close()
}

// gatewayStandIn is a loopback stand-in for the world's gateway. It answers every request as a finished stream, so a
// metered turn sent to it succeeds. It counts the connections it accepts and records each request's method, path and
// Claude session.
type gatewayStandIn struct {
	url, port string
	conns     atomic.Int64
	mu        sync.Mutex
	seen      []string
}

func newGatewayStandIn(t *testing.T) *gatewayStandIn {
	t.Helper()
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	g := &gatewayStandIn{url: "http://" + ln.Addr().String(), port: port}
	srv := &http.Server{
		ReadHeaderTimeout: time.Minute,
		ConnState: func(_ net.Conn, state http.ConnState) {
			if state == http.StateNew {
				g.conns.Add(1)
			}
		},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			g.mu.Lock()
			g.seen = append(g.seen, r.Method+" "+r.URL.Path+" "+r.Header.Get("X-Claude-Code-Session-Id"))
			g.mu.Unlock()
			w.Header().Set("Content-Type", "text/event-stream")
			const stop = "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
			if _, writeErr := io.WriteString(w, stop); writeErr != nil {
				t.Error(writeErr)
			}
		}),
	}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()
	t.Cleanup(func() {
		err := srv.Shutdown(context.WithoutCancel(t.Context()))
		if serveErr := <-served; !errors.Is(serveErr, http.ErrServerClosed) {
			err = errors.Join(err, serveErr)
		}
		if err != nil {
			t.Error(err)
		}
	})
	return g
}

func (g *gatewayStandIn) requests() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.seen)
}

// meteredTurn runs one metered Claude turn whose peer resolved base, and returns what the peer's exchange returned and
// whether the supervisor's turn saw any base URL.
func meteredTurn(t *testing.T, base string) (peer.Reply, bool, error) {
	t.Helper()
	peerSide, supervisorSide := net.Pipe()
	type result struct {
		reply peer.Reply
		err   error
	}
	done := make(chan result, 1)
	go func() {
		reply, err := exchange(t.Context(), peerSide, peer.Request{
			Harness: "claude", Model: "fixture-sonnet", Prompt: "fixture prompt", Session: "fixture-claude-session",
			BaseURL: base,
		}, "fixture-step")
		done <- result{reply, err}
	}()
	var leaked bool
	err := dispatch(t.Context(), supervisorSide, func(_ context.Context, tr *turn) (string, error) {
		leaked = tr.BaseURL != ""
		tr.meter = true
		return "fixture reply", nil
	})
	supervisorSide.Close()
	got := <-done
	peerSide.Close()
	if err != nil {
		t.Fatal(err)
	}
	return got.reply, leaked, got.err
}

// A metered turn's usage goes to the base URL its peer resolved from the launch, wherever that is, so the world's
// gateway sees a step only when the launch was routed to it. The URL stays in the peer: the supervisor's turn, whose
// request crosses the socket, never carries it.
func TestMeteredTurnGoesToTheLaunchBaseURL(t *testing.T) {
	t.Parallel()
	gw := newGatewayStandIn(t)
	reply, leaked, err := meteredTurn(t, gw.url)
	if err != nil || reply.Text != "fixture reply" {
		t.Fatalf("metered turn: %q, %v", reply.Text, err)
	}
	if leaked {
		t.Error("the base URL crossed to the supervisor")
	}
	if got, want := gw.requests(), []string{"POST /v1/messages fixture-claude-session"}; !slices.Equal(got, want) {
		t.Fatalf("gateway saw %q, want %q", got, want)
	}
}

// The controls of a metered turn's route. With no route the peer refuses to meter; with a route to a loopback address
// where no gateway listens, the request is refused. Either way the exchange fails, so the turn's usage is never
// recorded, nothing reaches the gateway, and the error quotes no part of the route.
func TestMeteredTurnWithoutTheGatewayRouteFails(t *testing.T) {
	t.Parallel()
	for name, base := range map[string]func(*gatewayStandIn) string{
		"no stamp":               func(*gatewayStandIn) string { return "" },
		"other loopback address": func(g *gatewayStandIn) string { return "http://127.0.0.2:" + g.port },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			gw := newGatewayStandIn(t)
			route := base(gw)
			reply, leaked, err := meteredTurn(t, route)
			if err == nil {
				t.Fatalf("metered turn with %s answered %q", name, reply.Text)
			}
			if leaked {
				t.Error("the base URL crossed to the supervisor")
			}
			if conns := gw.conns.Load(); conns != 0 {
				t.Fatalf("gateway accepted %d connections", conns)
			}
			if route != "" && (strings.Contains(err.Error(), "127.0.0.2") || strings.Contains(err.Error(), gw.port)) {
				t.Fatal("the failure quotes the route")
			}
		})
	}
}

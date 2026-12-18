package suite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"testing"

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
	meter      bool
	Structured json.RawMessage
	Calls      []peer.ToolCall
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
		finish(result.Failed)
	}
	if result.Failed {
		return result.Output, errors.New("peer command failed")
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
	if err := send.Encode(
		request{
			Request: p,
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
			if next.Meter {
				if err := accounting.Send(ctx, p.Session, p.Model, len(p.Prompt), len(next.Reply.Text)); err != nil {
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

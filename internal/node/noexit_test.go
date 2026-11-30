package node

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"testing"

	"github.com/joshsymonds/orrery/internal/holder"
)

// splitLink is a holder.Link whose holder is attached through one nodeLink and whose end is watched through another, so a
// test can answer the end watch apart from the attach.
type splitLink struct {
	attach *nodeLink
	end    *nodeLink
}

// Dial attaches the holder through the attach link.
func (l splitLink) Dial(ctx context.Context) (net.Conn, error) {
	return l.attach.Dial(ctx)
}

// Done closes once the end link's watch knows the holder has ended.
func (l splitLink) Done() <-chan struct{} {
	return l.end.Done()
}

// Exit returns the exit record that the end link's watch learned.
func (l splitLink) Exit() (holder.Exit, bool) {
	return l.end.Exit()
}

// HostLeft reports the end link's host, and whether its end watch did not get an answer.
func (l splitLink) HostLeft() (string, bool) {
	return l.end.HostLeft()
}

// noExitClient returns the Client of the host "remote" whose agent is at addr, on clock.
func noExitClient(addr string, clock *manualClock) *Client {
	return NewClient(ClientConfig{
		Name:    "remote",
		Address: addr,
		Dial:    (&net.Dialer{}).DialContext,
		Bound:   testBound,
		Clock:   clock,
		Secret:  testSecret,
	})
}

// endAgent is a fake agent that answers end ops with no exit record. It listens on loopback. When dropFirst is set, the
// first connection is closed once its request is read, unanswered, as an agent that cannot be reached leaves it. Each
// other connection is answered with an empty Response. The returned channel receives the outcome of each connection once
// it is served.
func endAgent(t *testing.T, dropFirst bool) (string, <-chan error) {
	t.Helper()
	ln := listenLoopback(t)
	t.Cleanup(func() {
		if err := ln.Close(); err != nil {
			t.Errorf("close the end agent: %v", err)
		}
	})
	served := make(chan error, 8)
	go func() {
		for n := 0; ; n++ {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			drop := dropFirst && n == 0
			go func() { served <- answerEnd(conn, drop) }()
		}
	}()
	return ln.Addr().String(), served
}

// answerEnd reads the request on conn, which must be an end op, and answers it with an empty Response, or closes conn
// unanswered when drop is set. It returns the outcome of the connection.
func answerEnd(conn net.Conn, drop bool) error {
	line, err := readLine(conn)
	if err != nil {
		return errors.Join(err, conn.Close())
	}
	var req Request
	if err = json.Unmarshal(line, &req); err != nil {
		return errors.Join(err, conn.Close())
	}
	if req.Op != OpEnd {
		return errors.Join(fmt.Errorf("end agent got a %s request, want end", req.Op), conn.Close())
	}
	if !drop {
		if err = json.NewEncoder(conn).Encode(Response{}); err != nil {
			return errors.Join(err, conn.Close())
		}
	}
	return conn.Close()
}

// TestNoExitRecordInterruptsNodeGone has a gone session on a host whose holder left no exit record. Its Wait returns a
// NoExitRecordError that names the host, and the host did not stop answering.
func TestNoExitRecordInterruptsNodeGone(t *testing.T) {
	t.Parallel()

	gone := &nodeGone{host: "remote", spool: bytes.NewReader(nil)}
	err := gone.Wait()
	var noExit *holder.NoExitRecordError
	if !errors.Is(err, holder.ErrNoExitRecord) || !errors.As(err, &noExit) {
		t.Fatalf("Wait of a gone session with no exit record = %v, want a NoExitRecordError matching ErrNoExitRecord", err)
	}
	if noExit.Host != "remote" || noExit.HostGone {
		t.Fatalf("NoExitRecordError = %+v, want host remote and HostGone false", *noExit)
	}
}

// TestNoExitRecordInterruptsNodeLinkHostGone has a session's holder end with no exit record, and its end watch reaches the
// host through a fake agent. When the first end is not answered, the watch records that the host left, and the end that
// follows carries no exit record, so the error sets HostGone. When the first end is answered with no exit record at once,
// HostGone is not set. Either way the error names the host.
func TestNoExitRecordInterruptsNodeLinkHostGone(t *testing.T) {
	for _, tc := range []struct {
		name      string
		id        string
		dropFirst bool
		ends      int
		hostGone  bool
	}{
		{name: "end not answered first", id: "unanswered", dropFirst: true, ends: 2, hostGone: true},
		{name: "end answered at once", id: "answered", dropFirst: false, ends: 1, hostGone: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			local, stateDir := nodeLocal(t)
			realAddr, kept := startNodeAgent(t, local, stateDir)
			launchSession(t, realAddr, tc.id)
			awaitKept(t, kept, tc.id)
			clock := newManualClock()
			endAddr, served := endAgent(t, tc.dropFirst)
			attach := noExitClient(realAddr, clock)
			link := splitLink{attach: attach.link(tc.id), end: noExitClient(endAddr, clock).link(tc.id)}
			ctx := t.Context()

			process, _, err := holder.ReattachLink(ctx, link, 0, holder.WireVersion)
			if err != nil {
				t.Fatalf("attach %s: %v", tc.id, err)
			}
			// The Process detaches, so the holder's end reaches it through the link alone and not through an exit frame.
			if err = process.Detach(); err != nil {
				t.Fatalf("detach %s: %v", tc.id, err)
			}
			if tc.dropFirst {
				// The end watch waits a retry on the clock once its first end goes unanswered. Its next end is answered
				// after the test fires that retry.
				clock.await(testBound / retriesPerBound).fire()
			}
			if err = attach.Stop(ctx, tc.id); err != nil {
				t.Fatalf("stop %s: %v", tc.id, err)
			}
			err = process.Wait()
			var noExit *holder.NoExitRecordError
			if !errors.Is(err, holder.ErrNoExitRecord) || !errors.As(err, &noExit) {
				t.Fatalf("Wait of %s = %v, want a NoExitRecordError matching ErrNoExitRecord", tc.id, err)
			}
			if noExit.Host != "remote" || noExit.HostGone != tc.hostGone {
				t.Fatalf("NoExitRecordError = %+v, want host remote and HostGone %t", *noExit, tc.hostGone)
			}
			for range tc.ends {
				if err = <-served; err != nil {
					t.Fatalf("end agent: %v", err)
				}
			}
		})
	}
}

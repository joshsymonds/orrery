package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/cli"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// Each Acquire waits at the broker boundary for the test Warden. Closing
// events breaks just the stream, not the client's process.
type shellCall struct {
	req    grants.Request
	events chan grants.Event
	ended  chan error
}

type shellWarden struct {
	enginehost.PoolCommands
	calls  chan shellCall
	prior  chan enginehost.ShellSource
	checks atomic.Int32
}

func (*shellWarden) Ruled() bool { return true }
func (w *shellWarden) Acquire(ctx context.Context, req grants.Request, send func(grants.Event) error) (err error) {
	call := shellCall{req: req, events: make(chan grants.Event, 2), ended: make(chan error, 1)}
	defer func() { call.ended <- err }()
	select {
	case w.calls <- call:
	case <-ctx.Done():
		return ctx.Err()
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case event, ok := <-call.events:
			if !ok {
				return nil
			}
			if event.Position < 0 {
				return grants.ErrRefused
			}
			if err := send(event); err != nil {
				return err
			}
		}
	}
}

func (w *shellWarden) serve(t *testing.T, repo string) string {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "d")
	ln, err := enginehost.Listen(protocol.SessionSocketPath(socket))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	pools := &enginehost.ShellPools{
		PoolCommands: w,
		Now:          func() time.Time { return time.Unix(100, 0) },
		Lookup: func(_ context.Context, host string, pid int, id string) (enginehost.ShellSource, error) {
			if host != "lab" || pid != os.Getpid() {
				return enginehost.ShellSource{}, errors.New("wrong origin")
			}
			if id != "" {
				select {
				case src := <-w.prior:
					return src, nil
				default:
					return enginehost.ShellSource{}, errors.New("no surviving grant")
				}
			}
			return enginehost.ShellSource{
				Inputs: enginehost.FleetInputs{
					Selection: fleet.Selection{Repository: repo},
					Origin:    &fleetv1.FleetMachine{MachineId: "lab", Incarnation: "boot"},
				},
			}, nil
		},
	}
	go func() { done <- enginehost.ServeWith(ctx, ln, enginehost.ServeConfig{Pools: pools, CallerHost: "lab"}) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	return socket
}

func (w *shellWarden) admit(t *testing.T, call shellCall, name string, attach bool) enginehost.ShellSource {
	t.Helper()
	req := call.req
	if req.Fleet == nil || req.Fleet.Binding == nil || req.Kind != "" || req.ClientPID != os.Getpid() ||
		req.ClientHost != "lab" ||
		len(req.Routes) != 1 ||
		!slices.Equal(req.Routes[0].Argv, req.Command) {
		t.Fatalf("bad shell occurrence: %+v", req)
	}
	b := req.Fleet.Binding
	member := grants.Member{Host: "lab", Pool: "tests", Name: "tests-1"}
	use := fleet.Use{
		DecisionID: "decision-" + name,
		Version:    fleet.RequestVersion{RequestID: b.RequestID, Revision: 1},
		Attempt: fleet.AttemptFence{
			RequestID: b.RequestID,
			AttemptID: "attempt-" + name,
			GrantID:   name,
			LeaseID:   "lease-" + name,
			HolderID:  "holder",
			Machine:   b.Origin,
		},
		Placement: fleet.Placement{
			RouteID:     "origin",
			Destination: b.Origin,
			HolderID:    "holder",
			Members:     []fleet.Member{fleet.Member(member)},
		},
	}
	reservation := &grants.Reservation{
		Use:        use,
		Route:      req.Routes[0],
		Reattached: attach,
		Check: func(_ context.Context, got fleet.Use) error {
			if got.Attempt != use.Attempt {
				return errors.New("wrong start fence")
			}
			w.checks.Add(1)
			return nil
		},
	}
	call.events <- grants.Event{Grant: &grants.Grant{ID: name, Members: []grants.Member{member}, Fleet: reservation}}
	t.Logf(
		"client=%s/%d request=%s decision=%s grant=%s attempt=%s reattached=%t",
		req.ClientHost,
		req.ClientPID,
		b.RequestID,
		use.DecisionID,
		name,
		use.Attempt.AttemptID,
		attach,
	)
	return enginehost.ShellSource{
		Original: &req,
		Prior:    use,
		Inputs:   enginehost.FleetInputs{Selection: b.Selection, Origin: b.Origin},
	}
}

func TestFleetR2_ShellClients(t *testing.T) {
	argv := helperArgv(t, "print")
	repo := setupProject(t, testsPoolFile+gateTable("lint", argv, 30, "tests = 1"), "")
	w := &shellWarden{calls: make(chan shellCall), prior: make(chan enginehost.ShellSource, 1)}
	socket := w.serve(t, repo)
	seen := map[string]bool{}
	for _, client := range []string{"run", "gate"} {
		args := []string{"gate", "lint"}
		if client == "run" {
			args = runCommandArgs(t, "print", "tests=1")
		}
		for _, decline := range []bool{true, false} {
			var out, stderr bytes.Buffer
			handler := runCommand
			if client == "gate" {
				handler = runGate
			}
			done := make(chan error, 1)
			go func() {
				done <- handler(t.Context(), globals{daemonSocket: socket}, args[1:], nil, &out, &stderr, os.Getenv)
			}()
			var call shellCall
			select {
			case call = <-w.calls:
			case result := <-done:
				t.Fatalf("%s ended before broker: %v %s", client, result, stderr.String())
			}
			if call.req.Fleet == nil || call.req.Fleet.Binding == nil || !slices.Equal(call.req.Command, argv) ||
				len(call.req.Needs) != 1 {
				t.Fatalf("%s: %+v", client, call.req)
			}
			id := call.req.Fleet.Binding.RequestID
			if id == "" || seen[id] {
				t.Fatal("reused occurrence", id)
			}
			seen[id] = true
			before := w.checks.Load()
			call.events <- grants.Event{Position: 1}
			select {
			case result := <-done:
				t.Fatal("returned while withheld", result)
			default:
			}
			want := 1
			code := 0
			if decline {
				call.events <- grants.Event{Position: -1}
				want = 0
				code = cli.ExitNoGrant
			} else {
				w.admit(t, call, client, false)
			}
			result := <-done
			starts := strings.Count(out.String(), "ran\n")
			if !errors.Is(result, statusError{code: code}) || starts != want || int(w.checks.Load()-before) != want ||
				(want == 1 && !strings.Contains(out.String(), "ORRERY_GRANT="+client+"\n")) {
				t.Fatalf("%s: %+v out=%s stderr=%s", client, result, out.String(), stderr.String())
			}
			if err := <-call.ended; !decline && !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			t.Logf(
				"%s client=%s/%d request=%s withheld starts=0 declined=%t starts=%d",
				client,
				call.req.ClientHost,
				call.req.ClientPID,
				id,
				decline,
				starts,
			)
		}
	}
	testShellStreams(t, w, socket, true)
	testShellStreams(t, w, socket, false)
}

type shellStarts chan string

func (s shellStarts) Write(data []byte) (int, error) { s <- string(data); return len(data), nil }

func testShellStreams(t *testing.T, w *shellWarden, socket string, decline bool) {
	t.Helper()
	args := runCommandArgs(t, "sleep", "tests=1")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	out := make(shellStarts, 4)
	var stderr bytes.Buffer
	done := make(chan error, 1)
	go func() { done <- runCommand(ctx, globals{daemonSocket: socket}, args[1:], nil, out, &stderr, os.Getenv) }()
	ready := func() string {
		select {
		case line := <-out:
			if !strings.HasPrefix(line, "ready ") {
				t.Fatal(line)
			}
			return line
		case err := <-done:
			t.Fatalf("%v %s", err, stderr.String())
			return ""
		}
	}
	before := w.checks.Load()
	await := func() shellCall {
		t.Helper()
		select {
		case c := <-w.calls:
			return c
		case err := <-done:
			t.Fatalf("run ended before broker: %v %s", err, stderr.String())
			return shellCall{}
		}
	}
	first := await()
	grantID := "first"
	if decline {
		grantID = "before-decline"
	}
	source := w.admit(t, first, grantID, false)
	pid := ready()
	w.prior <- source
	close(first.events)
	again := await()
	if again.req.GrantID != grantID || again.req.Fleet.Binding != source.Original.Fleet.Binding ||
		again.req.Fleet.Previous != nil {
		t.Fatal("lost same-grant identity")
	}
	w.admit(t, again, grantID, true)
	source.Stopped = true
	w.prior <- source
	again.events <- grants.Event{Stop: []grants.Member{{Name: "tests-1"}}}
	next := await()
	if next.req.GrantID != "" || next.req.Fleet.Previous == nil || *next.req.Fleet.Previous != source.Prior.Attempt ||
		next.req.Fleet.Binding != source.Original.Fleet.Binding {
		t.Fatal("missing stopped predecessor")
	}
	next.events <- grants.Event{Position: 1}
	if w.checks.Load()-before != 1 || len(out) != 0 {
		t.Fatal("restarted before a new ruling")
	}
	t.Logf("run lost-stream reconnect starts=1 stopped starts=1 free withheld starts=1 child=%s", pid)
	if decline {
		next.events <- grants.Event{Position: -1}
		select {
		case err := <-done:
			if !errors.Is(err, statusError{code: cli.ExitNoGrant}) || w.checks.Load()-before != 1 || len(out) != 0 ||
				!strings.Contains(stderr.String(), "refused to reclaim") {
				t.Fatalf("queued reoffer: %v %s", err, stderr.String())
			}
		case <-w.calls:
			t.Fatal("retried an explicitly declined reoffer")
		}
		t.Logf("free declined request=%s starts=1 new starts=0", source.Prior.Version.RequestID)
		return
	}
	w.admit(t, next, "second", false)
	second := ready()
	cancel()
	err := <-done
	if !errors.Is(err, statusError{code: sigtermStatus}) || w.checks.Load()-before != 2 || len(out) != 0 ||
		!strings.Contains(stderr.String(), "tests-1 were held") {
		t.Fatalf("%v %s", err, stderr.String())
	}
	if err := <-next.ended; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	t.Logf("free fresh decision starts=2 cancellation starts=2 child=%s", second)
}

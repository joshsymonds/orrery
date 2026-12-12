package enginehost

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/pools"
	"github.com/joshsymonds/orrery/internal/store"
)

// The host of the room-unused test, the peak each of its requests expects, and the reason its warden step admits with.
const (
	roomHost   = "box"
	roomPeak   = 3 << 30
	roomReason = "the holder uses none of its peak and the reading has room for both"
)

// roomAcquire is an Acquire of the room-unused test running on its own goroutine: queued is closed once the request
// has its queue position, and granted once it has its grant.
type roomAcquire struct {
	queued  chan struct{}
	granted chan struct{}
}

// startRoomAcquire queues a capture of project for one member of def on broker, under the test's context.
func startRoomAcquire(t *testing.T, broker *grants.Broker, def pools.Pool, project string) *roomAcquire {
	t.Helper()
	a := &roomAcquire{queued: make(chan struct{}), granted: make(chan struct{})}
	req := grants.Request{
		Project: project, Kind: grants.KindCapture, Host: roomHost, Pools: []pools.Pool{def},
		Needs: []grants.Need{{Pool: def.Name, Count: 1}}, Command: []string{"build", project}, ClientPID: os.Getpid(),
	}
	ctx := t.Context()
	go func() {
		// The call returns when the test's context ends, and its error is that end.
		_ = broker.Acquire(ctx, req, func(e grants.Event) error {
			switch {
			case e.Grant != nil:
				close(a.granted)
			case e.Position > 0:
				close(a.queued)
			}
			return nil
		})
	}()
	return a
}

// roomWaitingID returns the id of the request of project waiting on the board of broker.
func roomWaitingID(t *testing.T, broker *grants.Broker, project string) string {
	t.Helper()
	for _, wait := range broker.Board(roomHost).Waiting {
		if wait.Project == project {
			return wait.Request
		}
	}
	t.Fatalf("no request of project %s waits on %s", project, roomHost)
	return ""
}

// TestRoomUnusedWakeAdmitsWaitingRequestsEndToEnd runs the path that keeps a machine full, from the broker's wake to
// the grants, over a real broker and a real warden. A holder runs on a host with 4 GiB available and its whole 3 GiB
// peak is counted, so two more requests of 3 GiB each wait for memory, though the host's reading has room for one of
// them at a time and shows the holder using none. The broker wakes the warden with room unused for each, the first
// waking a step and the second the step after it. The warden's steps are shown each request's wake and the admit
// choice, and the second returns an admit of both in one list. The engine
// carries it out: both requests are granted beside the holder, and the board shows the warden's ruling on each run.
// The broker's sample and expectation are fixed and no timer of it fires, and the test waits only on the broker's
// events and wakes and on the warden's step starts.
func TestRoomUnusedWakeAdmitsWaitingRequestsEndToEnd(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, _ := openStore(t)
	wakes := make(chan grants.WardenWake, 16)
	steps := newWardenFakeSteps()
	var warden *Warden
	broker := grants.NewBroker(grants.Config{
		Host:    roomHost,
		Store:   st,
		Environ: []string{"PATH=" + os.Getenv("PATH")},
		Now:     wardenTestTime,
		Sample: func(context.Context, string) (grants.HostState, error) {
			return grants.HostState{PressureRead: true, MemTotal: 8 << 30, MemAvailable: 4 << 30, CPUs: 8}, nil
		},
		Expect: func(context.Context, string, string, string, grants.Kind, []string) (grants.Expectation, error) {
			return grants.Expectation{PeakBytes: roomPeak, CPUUsec: 1_000_000, WorkUsec: 1_000_000, Measured: true}, nil
		},
		AfterFunc: func(time.Duration, func()) func() bool {
			return func() bool { return true }
		},
		Wake: func(wake grants.WardenWake) {
			warden.Wake(ctx, wake)
			wakes <- wake
		},
	})
	t.Cleanup(broker.Close)
	warden = NewWarden(WardenConfig{
		Broker:     broker,
		Captures:   &wardenFakeCaptures{},
		Gatherers:  &wardenFakeGatherers{},
		Owner:      &wardenFakeOwner{},
		Steps:      steps,
		Store:      &wardenFakeStore{history: map[string][]store.ProcessRun{}},
		HostLoad:   func(context.Context, string) (node.Load, error) { return node.Load{LoadPercent: 12}, nil },
		Getenv:     wardenTestGetenv(t),
		Now:        wardenTestTime,
		After:      func(time.Duration) <-chan time.Time { return make(chan time.Time) },
		Tasks:      &wardenFakeTasks{},
		Live:       &wardenFakeLive{runs: map[string]LiveRun{}},
		Controller: wardenTestController,
		Home:       func(context.Context) (string, error) { return wardenTestHome, nil },
	})
	t.Cleanup(warden.Close)
	def := pools.Pool{
		Name: "work", Host: roomHost, Cap: 4, Members: []string{"m1", "m2", "m3"},
		Status: []string{"true"}, StatusLimit: time.Minute, Wake: []string{"true"}, WakeLimit: time.Minute,
		Admit: []string{"true"}, AdmitLimit: time.Minute,
	}

	// The holder's wait on the members the pool prepares wakes no one. The second request waits for memory behind the
	// holder's counted peak while the reading has room, which wakes the warden: that first step is left running while
	// the third queues, so the third's wake reaches the next step.
	holder := startRoomAcquire(t, broker, def, "holder")
	<-holder.granted
	second := startRoomAcquire(t, broker, def, "b")
	<-second.queued
	first := <-steps.starts
	third := startRoomAcquire(t, broker, def, "c")
	<-third.queued
	idB, idC := roomWaitingID(t, broker, "b"), roomWaitingID(t, broker, "c")
	named := map[string]bool{}
	for !named[idB] || !named[idC] {
		wake := <-wakes
		if len(wake.Reasons) != 1 || wake.Reasons[0] != grants.WakeRoomUnused {
			continue
		}
		why := strings.Join(wake.Why, "\n")
		for _, id := range []string{idB, idC} {
			if strings.Contains(why, "request "+id+" (") {
				named[id] = true
			}
		}
	}
	for _, wait := range broker.Board(roomHost).Waiting {
		if wait.Reason != grants.WaitMemory {
			t.Fatalf("request %s waits for %q, want memory behind the holder's counted peak", wait.Request, wait.Reason)
		}
	}

	steps.end(first, wardenDoneRow(`{"status":"done","choice":"wait","reason":"the holder was just granted"}`))
	look := <-steps.starts
	started := steps.stepStarts()
	for i, wants := range [][]string{
		{"by room unused.", "request " + idB + " (b, capture, waiting on memory)"},
		{
			"by room unused.", "request " + idC + " (c, capture, waiting on memory)",
			"- admit: requests, the ids of waiting requests, and reason.",
		},
	} {
		prompt := started[len(started)-2+i].Prompt
		for _, want := range wants {
			if !strings.Contains(prompt, want) {
				t.Errorf("prompt of step %d lacks %q:\n%s", i+1, want, prompt)
			}
		}
	}
	steps.end(look, wardenDoneRow(
		`{"status":"done","choice":"admit","requests":["`+idB+`","`+idC+`"],"reason":"`+roomReason+`"}`))
	<-second.granted
	<-third.granted
	warden.drives.Wait()

	board := broker.Board(roomHost)
	if len(board.Waiting) != 0 || len(board.Running) != 3 {
		t.Fatalf("board = %+v, want nothing waiting and three runs", board)
	}
	for _, run := range board.Running {
		want := grants.AdmitRuling{}
		switch run.Project {
		case "b":
			want = grants.AdmitRuling{Request: idB, Maker: WardenMaker, Reason: roomReason}
		case "c":
			want = grants.AdmitRuling{Request: idC, Maker: WardenMaker, Reason: roomReason}
		}
		if run.Admit != want {
			t.Errorf("ruling on the run of %s = %+v, want %+v", run.Project, run.Admit, want)
		}
	}
}

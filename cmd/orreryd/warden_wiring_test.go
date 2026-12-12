package main

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/pools"
	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/store"
)

// Synthetic values for the warden wiring test. The host, the role, the step, the words and the return are invented.
const (
	wardenWiringHost       = "warden-wiring-host"
	wardenWiringController = "warden-wiring-controller"
	wardenWiringRole       = "warden-wiring-agent"
	wardenWiringStep       = "warden-wiring-step"
	wardenWiringWords      = "the capture queue waits with nothing running"
	wardenWiringCause      = "nothing runs"
	// wardenWiringEnd is the end of the step that returns its turn done, as the step loop writes it.
	wardenWiringEnd = "done"
	// wardenWiringReturn is the return the warden's step ends with: a tell with the words above, under the cause above.
	wardenWiringReturn = `{"status":"done","choice":"tell","cause":"` + wardenWiringCause + `","words":"` +
		wardenWiringWords + `","reason":"synthetic"}`
)

// wardenWiringSteps is the Steps the warden starts its steps on in the test. Start records each step's start, and offers
// the step's end, the tell return, to the subscription the warden takes up next, so the step ends without a session.
type wardenWiringSteps struct {
	starts chan enginehost.StepStart
	sub    *enginehost.StepSubscription
}

// Start records start, and makes the step end with the tell return at once.
func (s *wardenWiringSteps) Start(_ context.Context, start enginehost.StepStart) (string, error) {
	s.sub = enginehost.NewStepSubscription([]string{wardenWiringStep})
	s.sub.Offer(store.StepRow{ID: wardenWiringStep, End: wardenWiringEnd, Result: wardenWiringReturn})
	s.starts <- start
	return wardenWiringStep, nil
}

// Subscribe returns the subscription Start offered the step's end to. The warden calls it on the goroutine that started
// the step, so it reads the subscription Start stored without a race.
func (s *wardenWiringSteps) Subscribe(context.Context, []string) (*enginehost.StepSubscription, error) {
	return s.sub, nil
}

// wardenWiringRouter is the notice router the warden's owner routes to. It records each notice and signals the test once
// one arrives. Changes and seen notices are nothing the warden's tell makes, so they record nothing.
type wardenWiringRouter struct {
	mu      sync.Mutex
	notices []route.Notice
	told    chan struct{}
}

// Notify records incoming, and signals the test without blocking.
func (r *wardenWiringRouter) Notify(_ context.Context, incoming route.Notice) {
	r.mu.Lock()
	r.notices = append(r.notices, incoming)
	r.mu.Unlock()
	select {
	case r.told <- struct{}{}:
	default:
	}
}

// Changed records nothing: the warden's tell changes no pane.
func (r *wardenWiringRouter) Changed(notice.Key) {}

// Seen records nothing: the warden's tell is not seen.
func (r *wardenWiringRouter) Seen(context.Context, notice.Key, int64) {}

// snapshot returns the notices recorded so far.
func (r *wardenWiringRouter) snapshot() []route.Notice {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.notices)
}

// TestWardenWiring checks that a --sessions orreryd hands the grants broker's warden wakes to its warden, and that a tell
// the warden makes reaches the notice router as one firing notice, keyed by the warden's name and titled with its
// cause, holding the warden's words and the board it read. The host has no alert inbox, so no notice stands. The
// holder takes the pool's only member and has no kind, so when the waiter with a kind queues behind it, nothing with a
// kind runs on the host and the broker wakes the warden. The wake comes while the warden is not built yet, so it waits
// until startWarden sets the warden, and the warden's step for the host is the proof that the wake reached it. The
// broker has no agent for the host, so the host's state is never read; the warden's step runs all the same, on the
// controller, in the warden's home under the state directory, which startWarden made a repository.
func TestWardenWiring(t *testing.T) {
	env := map[string]string{
		"XDG_STATE_HOME":  t.TempDir(),
		"XDG_CONFIG_HOME": t.TempDir(),
	}
	getenv := func(key string) string { return env[key] }
	path, err := store.Path(getenv)
	if err != nil {
		t.Fatalf("store path: %v", err)
	}
	st := openPaneStore(t, path)
	createAttentionEpic(t, st, "")
	writeRoutingFile(t, filepath.Join(env["XDG_CONFIG_HOME"], "orrery", "roles.toml"),
		"warden = \""+wardenWiringRole+"\"\n")

	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	logger := slog.New(slog.DiscardHandler)
	h := &sessionHost{}
	h.startBroker(ctx, wardenWiringHost, st, logger)
	t.Cleanup(h.stopBroker)

	argv := []string{"sh", "-c", "exit 0"}
	pool := pools.Pool{
		Name: "p", Host: wardenWiringHost, Cap: 1, Members: []string{"m1"},
		Status: argv, StatusLimit: time.Minute,
		Wake: argv, WakeLimit: time.Minute,
		Admit: argv, AdmitLimit: time.Minute,
	}
	need := []grants.Need{{Host: wardenWiringHost, Pool: pool.Name, Count: 1}}

	holdCtx, releaseHolder := context.WithCancel(t.Context())
	defer releaseHolder()
	granted := make(chan struct{}, 1)
	holderDone := make(chan error, 1)
	go func() {
		holderDone <- h.broker.Acquire(holdCtx, grants.Request{
			Project: "holder", Pools: []pools.Pool{pool}, Needs: need, ClientPID: os.Getpid(),
		}, func(e grants.Event) error {
			if e.Grant != nil {
				select {
				case granted <- struct{}{}:
				default:
				}
			}
			return nil
		})
	}()
	select {
	case <-granted:
	case err := <-holderDone:
		t.Fatalf("holder Acquire returned %v before it granted the member", err)
	}

	queued := make(chan struct{}, 1)
	waitDone := make(chan error, 1)
	waitCtx, cancelWait := context.WithCancel(t.Context())
	defer cancelWait()
	go func() {
		waitDone <- h.broker.Acquire(waitCtx, grants.Request{
			Project: "waiter", Kind: grants.KindCapture, Epic: attentionWiringEpic,
			Pools: []pools.Pool{pool}, Needs: need, ClientPID: os.Getpid(),
		}, func(e grants.Event) error {
			if e.Grant == nil {
				select {
				case queued <- struct{}{}:
				default:
				}
			}
			return nil
		})
	}()
	select {
	case <-queued:
	case err := <-waitDone:
		t.Fatalf("waiter Acquire returned %v before it queued", err)
	}
	waiting := h.broker.Board(wardenWiringHost).Waiting
	if len(waiting) != 1 {
		t.Fatalf("board of %s waits %d requests, want the one waiter", wardenWiringHost, len(waiting))
	}
	request := waiting[0].Request

	steps := &wardenWiringSteps{starts: make(chan enginehost.StepStart, 4)}
	router := &wardenWiringRouter{told: make(chan struct{}, 1)}
	hostLoad := func(context.Context, string) (node.Load, error) { return node.Load{}, nil }
	stateDir := env["XDG_STATE_HOME"]
	h.startWarden(ctx, st, steps, router, hostLoad, getenv, wardenWiringController, stateDir, logger)

	start := <-steps.starts
	if start.Task != "warden:"+wardenWiringHost {
		t.Fatalf("warden step task = %q, want warden:%s", start.Task, wardenWiringHost)
	}
	checkWardenOnController(t, h.broker.Board(wardenWiringHost).Sample, start, filepath.Join(stateDir, "warden"))
	<-router.told
	h.warden.Close()

	notices := router.snapshot()
	if len(notices) != 1 {
		t.Fatalf("routed %d notices for the one tell, want exactly one", len(notices))
	}
	got := notices[0]
	if want := (notice.Key{Alert: "queue warden on " + wardenWiringHost}); got.Key != want || got.State != firing {
		t.Errorf("notice key = %+v in state %q, want %+v firing", got.Key, got.State, want)
	}
	desk, err := got.Desk(ctx)
	if err != nil {
		t.Fatalf("desk notice: %v", err)
	}
	pushed, err := got.Push(ctx)
	if err != nil {
		t.Fatalf("push notification: %v", err)
	}
	wantTitle := "queue warden on " + wardenWiringHost + ": " + wardenWiringCause
	if desk.Title != wantTitle || pushed.Project != wantTitle || desk.State != firing {
		t.Errorf("desk title %q in state %q, push project %q; want %q firing",
			desk.Title, desk.State, pushed.Project, wantTitle)
	}
	for _, text := range []string{desk.Body, pushed.Summary} {
		for _, want := range []string{wardenWiringWords, "Board of host " + wardenWiringHost, request} {
			if !strings.Contains(text, want) {
				t.Errorf("notice text %q lacks %q", text, want)
			}
		}
	}
	if len(pushed.Options) != 0 {
		t.Errorf("push offers %d choices, want none", len(pushed.Options))
	}
}

// checkWardenOnController checks the start of a warden step whose host's last sample is sample: the host is unread, and
// the step runs all the same, on wardenWiringController, read-only at the HEAD of home, a repository with a commit.
func checkWardenOnController(t *testing.T, sample grants.HostSample, start enginehost.StepStart, home string) {
	t.Helper()
	if sample.Read || sample.Unread == "" {
		t.Errorf("sample of %s = %+v, want it unread, with why", wardenWiringHost, sample)
	}
	if start.Host != wardenWiringController || start.Workspace != home || start.Revision != "" || !start.ReadOnly {
		t.Errorf("warden step on host %q in %q at %q, read-only %v; want %s in %s at HEAD, read-only",
			start.Host, start.Workspace, start.Revision, start.ReadOnly, wardenWiringController, home)
	}
	if _, err := os.Stat(filepath.Join(home, ".git")); err != nil {
		t.Errorf("the warden's home %s is no repository: %v", home, err)
	}
}

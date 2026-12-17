package enginehost

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestMonitorCommandWaitAndLaunch(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := openTestStore(t, t.TempDir()+"/orrery.db")
	add := func(caller string) int64 {
		t.Helper()
		id, err := st.AddCommandRun(
			ctx,
			store.CommandRun{
				Caller:  caller,
				State:   store.CommandQueued,
				Created: watchAt(0),
				Limit:   time.Minute,
				Argv:    []string{"/bin/true"},
			},
		)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	id := add(commandCaller)
	other := add("another-step")
	pools := &commandWaitPools{
		waiting: true,
		waiter:  grants.WaiterStatus{CommandID: commandRunID(id), Reason: grants.WaitWarden},
	}
	cfg := stepRunConfig{id: commandCaller, store: st, pools: pools}
	input := func() string {
		return exceptionalMonitorInput(t, cfg, `{"command":"orrery command run --limit 60 -- /bin/true"}`)
	}
	got := input()
	watchLoopWantContains(t, got, commandRunID(id)+" queued for 3m0s, awaiting Warden")
	watchLoopWantContains(t, got, "Queue time is not execution time")
	if strings.Contains(got, commandRunID(other)+" queued") {
		t.Fatal("showed another step's command")
	}
	if err := st.RecordCommandLaunch(ctx, id, "gnomon", "grant", "holder", watchAt(170*time.Second)); err != nil {
		t.Fatal(err)
	}
	pools.waiting = false
	got = input()
	watchLoopWantContains(t, got, commandRunID(id)+" running on gnomon for 10s since launch")
	if strings.Contains(got, "queued for 3m0s") {
		t.Fatal("stale wait after launch")
	}
	pools.waiting = true
	pools.waiter.Since = watchAt(178 * time.Second)
	watchLoopWantContains(t, input(), commandRunID(id)+" queued for 2s, awaiting Warden")
	pools.waiter.CommandID = commandRunID(other)
	watchLoopWantContains(t, input(), commandRunID(id)+" running on gnomon for 10s since launch")
	if err := st.RecordCommandEnd(
		ctx,
		id,
		store.CommandEnd{State: "exited", Ended: watchAt(175 * time.Second)},
	); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(input(), "since launch") {
		t.Fatal("reported a finished command")
	}
}

func TestMemberCommandSleepsUntilDecision(t *testing.T) {
	t.Parallel()
	for _, choice := range []string{"approve", "deny"} {
		t.Run(choice, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			f := newCommandFixture(t, nil, "")
			home := t.TempDir()
			stepGateWriteFile(t, filepath.Join(home, "orrery", "pools.toml"), `[pools.gate]
host = "controller"
cap = 1
members = ["slot"]
wake = ["/bin/sh", "-c", "exit 0"]
status = ["/bin/sh", "-c", "exit 0"]
admit = ["/bin/sh", "-c", "exit 0"]
wake_limit = 60
status_limit = 60
admit_limit = 60
`)
			f.runs.cfg.Environ = gateEnv("XDG_CONFIG_HOME=" + home)
			revisit := make(chan func(), 1)
			broker := grants.NewBroker(
				grants.Config{
					Host:            "controller",
					Hosts:           map[string]grants.HostProcesses{commandHostName: nil},
					Store:           f.st,
					MemberAdmission: true,
					AfterFunc: func(d time.Duration, fire func()) func() bool {
						if d == 17*time.Second {
							revisit <- fire
							return func() bool { return false }
						}
						return time.AfterFunc(d, fire).Stop
					},
				},
			)
			t.Cleanup(broker.Close)
			broker.OnFleetWake(func(grants.FleetWake) {})
			f.runs.cfg.Pools = broker
			dir := t.TempDir()
			argv := []string{"/bin/sh", "-c", "echo started >> launches"}
			run := f.add(argv, argv, dir, "")
			done := f.launchAsync(run)
			if event := f.next(); event.ev.Queued == nil || event.ev.Queued.Reason != string(grants.WaitWarden) {
				t.Fatalf("initial event: %+v", event.ev)
			}
			decide := func(choice string, place, seconds int) {
				t.Helper()
				offers := broker.MemberOffers()
				if len(offers) != 1 {
					t.Fatalf("offers: %+v", offers)
				}
				if err := broker.DecideMembers(
					ctx,
					[]grants.MemberDecision{
						{Token: offers[0].Token, Choice: choice, Reason: "test ruling", Place: place, Seconds: seconds},
					},
				); err != nil {
					t.Fatal(err)
				}
			}
			decide("wait", 0, 17)
			select {
			case event := <-f.events:
				t.Fatalf("deferral reached caller: %+v", event)
			default:
			}
			if f.stored(run).State != store.CommandQueued {
				t.Fatal("deferral left the queue")
			}
			watch := stepRun{stepRunConfig: stepRunConfig{id: run.Caller, store: f.st, pools: broker}}
			watchLoopWantContains(t, watch.liveCommandClocks(ctx, time.Now()), commandRunID(run.ID)+" queued")
			watchLoopWantContains(t, watch.liveCommandClocks(ctx, time.Now()), "awaiting Warden")
			select {
			case fire := <-revisit:
				fire()
			default:
				t.Fatal("missing Warden recheck")
			}
			place := 0
			if choice == "approve" {
				place = 1
			}
			decide(choice, place, 0)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			end := f.stored(run).End
			data, err := os.ReadFile(filepath.Join(dir, "launches"))
			if choice == "approve" {
				if err != nil || string(data) != "started\n" || end.State != commandExited || end.Exit != 0 {
					t.Fatalf("launches %q, %v, end %+v", data, err, end)
				}
			} else if !errors.Is(err, os.ErrNotExist) || end.State != commandNotRun || !strings.Contains(end.Reason, "test ruling") {
				t.Fatalf("denial: %q, %v, end %+v", data, err, end)
			}
		})
	}
}

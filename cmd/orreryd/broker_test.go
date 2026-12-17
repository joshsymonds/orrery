package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/pools"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// TestShutdownKeepsLiveClientsGrant checks that shutdown leaves a live client's grant stored for the next orreryd. The
// broker startBroker starts holds a grant for this test's own process. Its context ends, as a signal ends it, and the
// held call must return ErrClosed: a call whose own context ends first ends its grant, which deletes the stored row.
func TestShutdownKeepsLiveClientsGrant(t *testing.T) {
	t.Parallel()
	const host = "box"
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	st, err := store.Open(t.Context(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})

	ctx, shutdown := context.WithCancel(t.Context())
	defer shutdown()
	h := &sessionHost{}
	h.startBroker(ctx, host, st, slog.New(slog.DiscardHandler))
	t.Cleanup(h.stopBroker)

	argv := []string{"sh", "-c", "exit 0"}
	pool := pools.Pool{
		Name: "p", Host: host, Cap: 1, Members: []string{"m1"},
		Status: argv, StatusLimit: time.Minute,
		Wake: argv, WakeLimit: time.Minute,
		Admit: argv, AdmitLimit: time.Minute,
	}
	// The held call's context ends only where the test ends it, so the broker's close is what ends the call first.
	holdCtx, cancelHold := context.WithCancel(t.Context())
	defer cancelHold()
	granted := make(chan *grants.Grant, 1)
	result := make(chan error, 1)
	go func() {
		result <- h.broker.Acquire(holdCtx, grants.Request{
			Project: "a", Pools: []pools.Pool{pool}, Needs: []grants.Need{{Pool: "p", Count: 1}},
			ClientPID: os.Getpid(),
		}, func(e grants.Event) error {
			if e.Grant != nil {
				granted <- e.Grant
			}
			return nil
		})
	}()

	var grant *grants.Grant
	select {
	case grant = <-granted:
	case err := <-result:
		t.Fatalf("Acquire returned %v before it granted a member", err)
	}
	rows, err := st.Grants(t.Context())
	if err != nil {
		t.Fatalf("read grants before shutdown: %v", err)
	}
	if len(rows) != 1 || rows[0].ID != grant.ID {
		t.Fatalf("stored grants before shutdown = %+v, want only grant %s", rows, grant.ID)
	}

	shutdown()
	if err := <-result; !errors.Is(err, grants.ErrClosed) {
		t.Fatalf("Acquire after shutdown = %v, want ErrClosed", err)
	}

	rows, err = st.Grants(t.Context())
	if err != nil {
		t.Fatalf("read grants after shutdown: %v", err)
	}
	if len(rows) != 1 || rows[0].ID != grant.ID {
		t.Fatalf("stored grants after shutdown = %+v, want only grant %s", rows, grant.ID)
	}
}

type memberSteps struct {
	*wardenWiringSteps
}

func (s memberSteps) Start(_ context.Context, start enginehost.StepStart) (string, error) {
	s.starts <- start
	return wardenWiringStep, nil
}

func TestMemberBrokerWiring(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	st := openPaneStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	h := &sessionHost{grantHosts: map[string]grants.HostProcesses{"member": nil}}
	h.startBroker(t.Context(), "controller", st, slog.New(slog.DiscardHandler))
	t.Cleanup(h.stopBroker)
	argv := []string{"sh", "-c", "exit 0"}
	p := pools.Pool{
		Name:        "p",
		Host:        "controller",
		Cap:         1,
		Members:     []string{"m"},
		Status:      argv,
		Wake:        argv,
		Admit:       argv,
		StatusLimit: time.Minute,
		WakeLimit:   time.Minute,
		AdmitLimit:  time.Minute,
	}
	dir := t.TempDir()
	writeRoutingFile(t, filepath.Join(dir, "orrery", "role-definitions.toml"), roleDefinitionsText("warden"))
	getenv := func(key string) string {
		if key == "XDG_CONFIG_HOME" {
			return dir
		}
		return ""
	}
	steps := memberSteps{
		&wardenWiringSteps{
			starts: make(chan enginehost.StepStart, 1),
			sub:    enginehost.NewStepSubscription([]string{wardenWiringStep}),
		},
	}
	h.startFleetWarden(
		t.Context(),
		st,
		steps,
		nil,
		"controller",
		dir,
		func(context.Context) (string, error) { return dir, nil },
		getenv,
		time.After,
		slog.New(slog.DiscardHandler),
	)
	t.Cleanup(h.fleetWarden.Close)
	result := make(chan error, 1)
	granted := make(chan struct{}, 1)
	go func() {
		req := grants.Request{
			Host: "member", Project: "demo", ClientPID: os.Getpid(),
			Pools: []pools.Pool{p}, Needs: []grants.Need{{Pool: "p", Count: 1}},
			Starting: grants.Requirement{Cores: 2},
		}
		result <- h.broker.Acquire(ctx, req, func(e grants.Event) error {
			if e.Grant != nil {
				granted <- struct{}{}
			}
			return nil
		})
	}()
	var prompt string
	select {
	case <-granted:
		t.Fatal("member granted without Warden")
	case step := <-steps.starts:
		prompt = step.Prompt
		if !step.ReadOnly || !strings.Contains(step.Prompt, "demo") || step.Host != "controller" {
			t.Fatal("wrong Warden step")
		}
	case err := <-result:
		t.Fatalf("member failed: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("member never woke Warden")
	}
	offers := h.broker.MemberOffers()
	if len(offers) != 1 || offers[0].Origin != "member" || offers[0].Expected.Cores() != 2 {
		t.Fatalf("offers: %+v", offers)
	}
	if !strings.Contains(prompt, "row 1 request=") || strings.Contains(prompt, offers[0].Token) {
		t.Fatal("expected one indexed row without the private broker token")
	}
	steps.sub.Offer(store.StepRow{
		ID:     wardenWiringStep,
		End:    wardenWiringEnd,
		Result: `{"status":"done","decisions":[{"rows":[1],"choice":"approve","place":1,"reason":"available","seconds":0}]}`,
	})
	select {
	case <-granted:
	case err := <-result:
		t.Fatal(err)
	case <-time.After(5 * time.Second):
		t.Fatal("caller never got approval")
	}
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

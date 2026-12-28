package delivery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

type snapshotCounter struct {
	hostexec.Host
	requested bool
}

func (n *snapshotCounter) RunCommand(_ context.Context, q *wire.CommandWork) (*wire.CommandAnswer, error) {
	if q.Operation == snapshotCommand {
		n.requested = true
		return nil, context.Canceled
	}
	return &wire.CommandAnswer{}, nil
}

func TestLeaseStartsInsideWindow(t *testing.T) {
	node := &snapshotCounter{}
	c := &Controller{steps: placementSteps(hostexec.Map{"remote": node})}
	packTransfer <- struct{}{}
	defer func() { <-packTransfer }()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := c.snapshotWorkspace(ctx, &v1.Invocation{Host: "remote"}, &v1.Schedule{}, "", "")
	if node.requested || !errors.Is(err, context.Canceled) {
		t.Fatal("leased a snapshot while waiting for transfer capacity", err)
	}
}

func TestReassignedTransfer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &Controller{root: t.TempDir(), fleetWake: make(chan struct{}, 1)}
		r := fleet.Reservation{
			Ticket:  fleet.Ticket{Request: "job", Fence: 1},
			Host:    "a",
			Phase:   fleet.Reserved,
			Request: fleet.Request{ID: "job"},
		}
		dir := c.flightDir(r.Request.ID)
		if err := os.MkdirAll(dir, dirMode); err != nil {
			t.Fatal(err)
		}
		if err := persist(filepath.Join(dir, orderFile), &order{Request: r.Request}); err != nil {
			t.Fatal(err)
		}
		end, err := beginPackWrite(t.Context(), "a", mebibyte, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer end()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		c.fly(ctx, r)
		synctest.Wait()
		r.Host = "b"
		r.Ticket.Fence++
		c.fly(ctx, r)
		synctest.Wait()
		select {
		case <-c.fleetWake:
		default:
			t.Fatal("old driver still waiting on a after admission on b")
		}
	})
}

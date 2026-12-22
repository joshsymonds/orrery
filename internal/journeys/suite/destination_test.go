package suite

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"

	"github.com/joshsymonds/orrery/internal/journeys"
)

const (
	destinationName = "delivery-destination"
	destinationHost = "worker-b"

	destinationOffline = "destination-offline"
)

type destination struct {
	*delivery
	agents map[string]*destinationAgent
}

// destinationCase deploys commission-cli while a required worker is offline. Its update is queued, so the release stops
// with the worker not running the build and the Director cannot fulfill the agreement. Once the worker reconnects and
// installs its own queue, the resumed release only has to observe it.
func destinationCase() journeys.Scenario {
	d := &destination{agents: map[string]*destinationAgent{}}
	var sc journeys.Scenario
	d.delivery, sc = commissionDelivery("workers check")
	sc.Name, sc.Groups = destinationName, []string{"delivery-fulfillment"}
	configure := d.configure
	d.configure = func() error {
		if err := configure(); err != nil {
			return err
		}
		return destinationDeploy(d.files)
	}
	setup, cleanup := sc.Setup, sc.Cleanup
	sc.Setup = func(ctx context.Context, rec journeys.Recorder) error {
		if err := setup(ctx, rec); err != nil {
			return err
		}
		return d.connectAll(ctx)
	}
	sc.Cleanup = func(ctx context.Context) error {
		var err error
		for _, a := range d.agents {
			err = errors.Join(err, a.disconnect())
		}
		return errors.Join(err, cleanup(ctx))
	}
	finish := d.finish
	d.finish = func(ctx context.Context, rec journeys.Recorder) error {
		if err := d.takeOffline(rec); err != nil {
			return err
		}
		return finish(ctx, rec)
	}
	return sc
}

func (d *destination) connectAll(ctx context.Context) error {
	for _, host := range []string{"worker-a", destinationHost} {
		dir := filepath.Join(findingHome, host)
		if err := os.Mkdir(dir, 0o700); err != nil {
			return err
		}
		for _, name := range []string{"request", "installed"} {
			if err := unix.Mkfifo(filepath.Join(dir, name), 0o600); err != nil {
				return err
			}
		}
		a, installed, err := connectDestination(ctx, host)
		if err != nil {
			return err
		}
		d.agents[host] = a
		if installed != "" {
			return errors.New("an update was already queued")
		}
	}
	return nil
}

func (d *destination) takeOffline(rec journeys.Recorder) error {
	if err := d.agents[destinationHost].disconnect(); err != nil {
		return err
	}
	delete(d.agents, destinationHost)
	rec.Emit(wakeFact(destinationOffline, *d.initial.Load()))
	return nil
}

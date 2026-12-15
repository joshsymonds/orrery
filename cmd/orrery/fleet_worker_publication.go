package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"

	"github.com/joshsymonds/orrery/internal/fleet"
	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/node"
)

// Retain the authenticated snapshot separately from the private files.
type fixedInstallation struct {
	record  workerRecord
	release fi.RuntimeRelease
	current func(context.Context) (fi.RuntimeRelease, error)
}

func (i *fixedInstallation) valid(ctx context.Context, root string, record workerRecord) bool {
	id, err := fi.Published(root, "fixed.json")
	actual, aerr := json.Marshal(record)
	expected, eerr := json.Marshal(i.record)
	if err != nil || aerr != nil || eerr != nil || !record.MatchesCommitment(id) || !bytes.Equal(actual, expected) {
		return false
	}
	var pinned fi.RuntimeRelease
	if readWorkerRecord(root, "release.json", &pinned) != nil || pinned != i.release {
		return false
	}
	current, err := i.current(ctx)
	return err == nil && current == i.release
}

func (h workerHost) install(ctx context.Context, state WorkerState, secretFile string) (*fixedInstallation, error) {
	secret, err := node.ReadSecret(secretFile)
	if err != nil {
		return nil, errWorkerRecord
	}
	_, port, err := net.SplitHostPort(state.Relay)
	if err != nil {
		return nil, errWorkerRecord
	}
	worker, err := hostrelay.InstallationEndpoint(ctx, h.who, state.Name, net.JoinHostPort(state.Name, port))
	if err != nil {
		return nil, fmt.Errorf("local service identity: %w", err)
	}
	controller, err := hostrelay.InstallationEndpoint(ctx, h.who, state.Controller, state.Relay)
	if err != nil {
		return nil, fmt.Errorf("controller identity: %w", err)
	}
	local := hostrelay.InstallLocal{Worker: worker, Controller: controller}
	return h.exchange(ctx, state, local, secret)
}

func (h workerHost) exchange(
	ctx context.Context,
	state WorkerState,
	local hostrelay.InstallLocal,
	secret string,
) (*fixedInstallation, error) {
	if !state.remote() {
		return nil, errWorkerRecord
	}
	release, err := h.release(ctx)
	if err != nil {
		return nil, fmt.Errorf("accepted worker package: %w", err)
	}
	runtime := h.releaseReader(state.StateDir)
	runtime.Release = h.release
	installed, err := runtime.Verify(ctx, release.Commit)
	if err != nil {
		return nil, fmt.Errorf("installed worker: %w", err)
	}
	restrictions, err := runtime.ServiceDefaults(ctx, release)
	if err != nil {
		return nil, fmt.Errorf("local worker restrictions: %w", err)
	}
	deployment := fi.FixedEquipment(state.Name, local.Worker.Principal, release, installed.Pins)
	owner := deployment.Expected.ServiceIdentity
	local.Observe = h.observation(state, runtime, release, &deployment)
	var accepted *fixedInstallation
	publish := func(call context.Context, binding fi.FixedBinding, c hostrelay.InstallCommit) error {
		commitment := c.Commitment
		measured, _, _, readErr := local.Observe(call)
		if readErr != nil || !fleetinventory.SameBinding(measured, binding.Worker) || binding.Owner != owner ||
			binding.Journal != c.Journal {
			return errWorkerRecord
		}
		dep := deployment
		dep.Pins.Policy, dep.Pins.Capabilities = commitment.WorkPolicy, commitment.Capabilities
		record := workerRecord{Local: &restrictions, Binding: binding, Deployment: dep, Commitment: &commitment}
		candidate := &fixedInstallation{record: record, release: release, current: h.release}
		if state.publication != nil {
			if !state.publication.valid(call, state.StateDir, record) {
				return errWorkerRecord
			}
		} else if publishErr := h.publish(call, state, candidate, runtime); publishErr != nil {
			return publishErr
		}
		accepted = candidate
		return nil
	}
	cfg := hostrelay.ForwardConfig{Address: state.Relay, Secret: secret}
	if err = hostrelay.InstallFixed(
		ctx,
		cfg,
		h.who,
		hostrelay.InstallWorker{InstallLocal: local, Publish: publish},
	); err != nil {
		return nil, fmt.Errorf("fixed installation: %w", err)
	}
	if accepted == nil {
		return nil, errWorkerRecord
	}
	return accepted, nil
}

func (h workerHost) checkEquipment(
	call context.Context,
	state WorkerState,
	dep fi.Deployment,
	worker fleet.Authority,
) error {
	if err := os.Mkdir(state.StateDir, 0700); err != nil && !os.IsExist(err) {
		return fmt.Errorf("private state: %w", err)
	}
	physical, err := filepath.EvalSymlinks(state.StateDir)
	if err != nil || physical != state.StateDir {
		return errWorkerRecord
	}
	probe := fi.ServiceReader{
		Root:         state.StateDir,
		Controller:   state.Controller,
		Now:          state.Clock.Now,
		Deployment:   func(string) (fi.Deployment, error) { return dep, nil },
		Authenticate: func() (fi.ServicePeer, bool) { return dep.Expected, true },
		ServiceRead:  h.command,
		Observe:      h.command,
	}
	ep, _, err := probe.Endpoint(call, state.Name)
	if err != nil || !fleetinventory.SameBinding(ep.Host, worker) {
		return errWorkerRecord
	}
	return nil
}

func (h workerHost) observation(
	state WorkerState,
	runtime fi.RuntimeReader,
	release fi.RuntimeRelease,
	deployment *fi.Deployment,
) func(context.Context) (fleet.Authority, fi.ServiceIdentity, fi.RuntimeRelease, error) {
	owner := deployment.Expected.ServiceIdentity
	return func(call context.Context) (fleet.Authority, fi.ServiceIdentity, fi.RuntimeRelease, error) {
		current, readErr := h.release(call)
		if readErr != nil || current != release {
			return fleet.Authority{}, owner, current, errWorkerRecord
		}
		if _, readErr = runtime.Verify(call, release.Commit); readErr != nil {
			return fleet.Authority{}, owner, current, errWorkerRecord
		}
		machine, readErr := deployment.EquipmentBinding(call, state.Clock.Now, h.command)
		if readErr != nil {
			return fleet.Authority{}, owner, current, fmt.Errorf("fixed equipment: %w", readErr)
		}
		return machine, owner, current, nil
	}
}

func (h workerHost) publish(
	call context.Context,
	state WorkerState,
	candidate *fixedInstallation,
	runtime fi.RuntimeReader,
) error {
	record := candidate.record
	commitment := record.Commitment
	if probeErr := h.checkEquipment(call, state, record.Deployment, record.Binding.Worker); probeErr != nil {
		return probeErr
	}
	sources := fi.StartupSources{
		Release:    h.release,
		Deployment: func(context.Context) (fi.DeploymentID, error) { return commitment.Deployment, nil },
	}
	publisher := fi.Publication{Root: state.StateDir, Sources: sources, Running: runtime.Deployment}
	if err := publisher.Worker(call, commitment.Deployment, candidate.release, record); err != nil {
		return fmt.Errorf("publish worker: %w", err)
	}
	return nil
}

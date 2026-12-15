package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"syscall"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/node"
)

// These are service-owned records. No address or selector in them can
// redirect the node away from its configured controller.
type workerRecord = fleetinstall.WorkerRecord

type workerHost struct {
	evaluate   fleetinstall.IsolatedBuild
	secretFile string
	release    func(context.Context) (fleetinstall.RuntimeRelease, error)
	deployment func(context.Context) (fleetinstall.DeploymentID, error)
	local      func(context.Context, fleetinstall.DeploymentID, *fv.FleetRequest, fleet.Route) (localDeployment, error)
	getenv     func(string) string
	ready      *atomic.Pointer[fleetinstall.Destination]
	who        node.WhoIs
	clock      clock.Clock
	executable func() (string, error)
	command    func(context.Context, hostexec.CommandCall) ([]byte, error)
	build      fleetinstall.ProduceTools
}

var errWorkerRecord = errors.New("unavailable private worker authority")

func readWorkerRecord(root, name string, out any) error {
	physical, err := filepath.EvalSymlinks(root)
	if err != nil || physical != root || !filepath.IsAbs(root) {
		return errWorkerRecord
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		return errWorkerRecord
	}
	path := filepath.Join(root, name)
	info, err = os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return errWorkerRecord
	}
	if name == "receipt-view.json" && !privateReceiptGrant(info) {
		return errWorkerRecord
	}
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil || json.Unmarshal(data, out) != nil {
		return errWorkerRecord
	}
	return nil
}

func privateReceiptGrant(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Geteuid() && stat.Nlink == 1
}

func (h workerHost) runtime(ctx context.Context, root, commit string) (fleetinstall.Runtime, error) {
	installed, err := h.releaseReader(root).Verify(ctx, commit)
	if err != nil {
		return fleetinstall.Runtime{}, fmt.Errorf("verify installed runtime: %w", err)
	}
	return installed, nil
}

func (h workerHost) releaseReader(root string) fleetinstall.RuntimeReader {
	return fleetinstall.RuntimeReader{
		Deployment: func(context.Context) (string, error) {
			path, err := h.executable()
			if err != nil || filepath.Base(path) != "orrery" || filepath.Base(filepath.Dir(path)) != "bin" {
				return "", errWorkerRecord
			}
			return filepath.Dir(filepath.Dir(path)), nil
		},
		Release: func(context.Context) (fleetinstall.RuntimeRelease, error) {
			var release fleetinstall.RuntimeRelease
			err := readWorkerRecord(root, "release.json", &release)
			return release, err
		},
	}
}

func (state WorkerState) record() (workerRecord, error) {
	root := state.StateDir
	var current workerRecord
	if err := readWorkerRecord(root, "fixed.json", &current); err != nil {
		return workerRecord{}, err
	}
	if current.Commitment != nil || state.publication != nil || current.Deployment.Scoped {
		if state.publication == nil || !current.Deployment.Scoped ||
			!state.publication.valid(context.Background(), root, current) {
			return workerRecord{}, errWorkerRecord
		}
		return current, nil
	}
	return state.legacyRecord(current)
}

func (state WorkerState) legacyRecord(current workerRecord) (workerRecord, error) {
	expected := current.Deployment.Expected
	pins := current.Deployment.Pins
	if _, err := os.Lstat(filepath.Join(state.StateDir, "generation.json")); !os.IsNotExist(err) {
		return workerRecord{}, errWorkerRecord
	}
	policy, catalog, err := current.PolicyPins()
	if err != nil || !current.Binding.Valid() || expected.ServiceIdentity != current.Binding.Owner ||
		!expected.Node || !expected.Local || expected.Name != state.Name || current.Binding.Controller.Name != state.Controller ||
		!proto.Equal(policy, pins.Policy) || !proto.Equal(catalog, pins.Capabilities) {
		return workerRecord{}, errWorkerRecord
	}
	return current, nil
}

func (h workerHost) sources(
	ctx context.Context,
	state WorkerState,
) (hostrelay.FixedPeer, fleetinstall.ServiceReader, fleetinstall.Site, error) {
	root := state.StateDir
	record, err := state.record()
	read := func() (workerRecord, error) {
		current, readErr := state.record()
		if readErr != nil || !record.Binding.Matches(current.Binding) {
			return workerRecord{}, errWorkerRecord
		}
		return current, nil
	}
	if err != nil {
		return hostrelay.FixedPeer{}, fleetinstall.ServiceReader{}, fleetinstall.Site{}, err
	}
	peer := hostrelay.FixedPeer{
		Binding: record.Binding,
		Current: func(context.Context) (fleetinstall.FixedBinding, error) {
			current, readErr := read()
			return current.Binding, readErr
		},
	}
	reader := fleetinstall.ServiceReader{Root: root, Controller: state.Controller, Now: state.Clock.Now,
		Deployment: func(name string) (fleetinstall.Deployment, error) {
			current, readErr := read()
			if name != state.Name || readErr != nil {
				return fleetinstall.Deployment{}, errWorkerRecord
			}
			return current.Deployment, nil
		},
		Authenticate: func() (fleetinstall.ServicePeer, bool) {
			current, readErr := read()
			return current.Deployment.Expected, readErr == nil
		},
		ServiceRead: h.command, Observe: h.command,
		Runtime: func(call context.Context) (fleet.ExecutionPins, error) {
			current, readErr := read()
			if readErr != nil {
				return fleet.ExecutionPins{}, readErr
			}
			pins := current.Deployment.Pins
			runtime, readErr := h.runtime(call, root, pins.Helper.GetVersion())
			if readErr != nil {
				return fleet.ExecutionPins{}, readErr
			}
			pins.Helper, pins.Runner = runtime.Pins.Helper, runtime.Pins.Runner
			return pins, nil
		},
	}
	if _, err = reader.Runtime(ctx); err != nil {
		return hostrelay.FixedPeer{}, fleetinstall.ServiceReader{}, fleetinstall.Site{}, fmt.Errorf(
			"installed runtime: %w",
			err,
		)
	}
	if h.deployment != nil || h.local != nil {
		return peer, reader, fleetinstall.GrantSite(h.publications(state).current), nil
	}
	return peer, reader, h.site(root, read), nil
}

func workerSiteName(id string) string {
	return fmt.Sprintf("site-%x.json", sha256.Sum256([]byte(id)))
}

func (h workerHost) site(root string, read func() (workerRecord, error)) fleetinstall.Site {
	return fleetinstall.Site{
		Read: func(call context.Context, id string, route fleet.Route) (fleetinstall.SiteWork, error) {
			var work fleetinstall.SiteWork
			current, readErr := read()
			name := workerSiteName(id)
			if readErr != nil || readWorkerRecord(root, name, &work) != nil || work.Job.Binding.RequestID != id ||
				work.Candidate.Route != route ||
				!fleetinventory.SameBinding(current.Binding.Worker, work.Endpoint.Worker) {
				return fleetinstall.SiteWork{}, errWorkerRecord
			}
			installed, readErr := h.runtime(call, root, current.Deployment.Pins.Helper.GetVersion())
			if readErr != nil || !proto.Equal(installed.Pins.Runner, work.Local.Tool.Runner) ||
				!proto.Equal(installed.Pins.Helper, work.Endpoint.Helper) {
				return fleetinstall.SiteWork{}, errWorkerRecord
			}
			work.Deployment = current.Policy
			work.Local.Tool.Provisioner = installed.Provisioner
			if viewErr := h.authorizeView(root, current.Binding, &work); viewErr != nil {
				return fleetinstall.SiteWork{}, viewErr
			}
			return work, nil
		},
	}
}

func initializeWorker(ctx context.Context, cfg *nodeConfig, name, dir string, logger *slog.Logger) {
	if cfg.controllerForm() || cfg.installation != nil || cfg.fixed != nil || name == cfg.controller {
		return
	}
	host := cfg.worker.defaults()
	if host.clock == nil {
		current, err := clock.FromEnv(host.getenv)
		if err != nil {
			logger.WarnContext(ctx, "worker clock unavailable", "error", err)
			return
		}
		host.clock = current
	}
	state := WorkerState{
		Name:       name,
		Controller: cfg.controller,
		Relay:      cfg.relay,
		StateDir:   filepath.Join(dir, "fleet-worker"),
		Getenv:     host.getenv,
		Clock:      host.clock,
	}

	if err := prepareInstallation(ctx, &host, &state, cfg.secretFile); err != nil {
		logger.WarnContext(ctx, "fixed installation unavailable", "host", name, "error", err)
		return
	}
	service := hostrelay.WorkerService{Destination: host.ready.Load, Installation: host.command}
	host.receiptService(state, &service)
	sources := WorkerSources{
		Read: func(c context.Context, state WorkerState) (hostrelay.FixedPeer, fleetinstall.ServiceReader, fleetinstall.Site, error) {
			peer, reader, site, readErr := host.sources(c, state)
			site.Publication = host.publication(state, peer, &service)
			if state.publication != nil {
				pub := host.publications(state)
				pub.publication = site.Publication
				service.Approve = pub.accept
			} else if host.deployment != nil && host.local != nil {
				service.Approve = host.publications(state).accept
			}
			return peer, reader, site, readErr
		},
		Build: host.build,
		Open: func(peer hostrelay.FixedPeer) fleetinstall.OpenController {
			return host.controllerOpener(state, cfg.secretFile, &service, peer)
		},
	}
	services, err := NewWorkerServices(ctx, state, sources)
	if err != nil {
		logger.WarnContext(ctx, "fixed worker unavailable", "error", err)
		return
	}
	service.Receive, service.Build = services.Receive, services.Build
	service.Tools = host.buildExchange(state, services)
	services.Fixed.ready = host.ready
	cfg.fixed = services.Fixed
}

func (h workerHost) defaults() workerHost {
	if h.getenv == nil {
		h.getenv = os.Getenv
	}
	if h.who == nil {
		h.who = node.Tailnet()
	}
	if h.ready == nil {
		h.ready = new(atomic.Pointer[fleetinstall.Destination])
	}
	if h.command == nil {
		local := hostexec.NewLocal()
		h.command = func(ctx context.Context, call hostexec.CommandCall) ([]byte, error) {
			probe, cancel := context.WithTimeout(ctx, reportTimeout)
			defer cancel()
			return local.Command(probe, call)
		}
	}
	if h.executable == nil {
		h.executable = os.Executable
	}
	return h
}

func prepareInstallation(ctx context.Context, host *workerHost, state *WorkerState, secretFile string) error {
	_, sealErr := os.Lstat(filepath.Join(state.StateDir, "generation.json"))
	_, legacyErr := os.Lstat(filepath.Join(state.StateDir, "fixed.json"))
	if os.IsNotExist(sealErr) && legacyErr == nil {
		return nil
	}
	if host.release == nil {
		host.release = fleetinstall.InstalledRelease
	}
	installation, err := host.install(ctx, *state, secretFile)
	if err != nil {
		return err
	}
	state.publication = installation
	host.deployment = state.currentDeployment
	host.secretFile = secretFile
	return nil
}

func (state WorkerState) currentDeployment(call context.Context) (fleetinstall.DeploymentID, error) {
	if call.Err() != nil {
		return fleetinstall.DeploymentID{}, errWorkerRecord
	}
	current, err := state.record()
	if err != nil {
		return fleetinstall.DeploymentID{}, err
	}
	return current.Commitment.Deployment, nil
}

func (h workerHost) controllerOpener(
	state WorkerState,
	secretFile string,
	service *hostrelay.WorkerService,
	peer hostrelay.FixedPeer,
) fleetinstall.OpenController {
	var opened atomic.Bool
	return func(live context.Context, id fleetinstall.ServiceIdentity) (fleetinstall.ControllerLink, error) {
		if state.publication != nil && opened.Swap(true) {
			if _, installErr := h.install(live, state, secretFile); installErr != nil {
				return nil, installErr
			}
		}
		secret, readErr := node.ReadSecret(secretFile)
		if readErr != nil {
			return nil, errWorkerRecord
		}
		fwd := hostrelay.ForwardConfig{Address: state.Relay, Secret: secret}
		return service.Open(fwd, h.who, peer)(live, id)
	}
}

func (cfg nodeConfig) spotOrigin(dir string) func(context.Context, string) error {
	if cfg.controllerForm() || cfg.relay == "" || cfg.secretFile == "" {
		return nil
	}
	return func(ctx context.Context, ticket string) error {
		secret, err := node.ReadSecret(cfg.secretFile)
		if err != nil {
			return errWorkerRecord
		}
		executable, err := exec.LookPath("ssh")
		if err != nil || !filepath.IsAbs(executable) {
			return errWorkerRecord
		}
		return hostrelay.ServeSpotOrigin(
			ctx,
			hostrelay.ForwardConfig{Address: cfg.relay, Secret: secret},
			node.Tailnet(),
			ticket,
			dir,
			executable,
		)
	}
}

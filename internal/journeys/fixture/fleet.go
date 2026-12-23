package fixture

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/tailnet"
)

const (
	relay          = "127.0.0.1:18182"
	membershipFile = "/work/fleet.secret"
)

type member struct{ name, ip string }

func workers() []member {
	return []member{{"worker-a", "127.0.0.2"}, {"worker-b", "127.0.0.3"}}
}

type fleet struct {
	api   *tailnet.Server
	links map[string]*tailnet.Link
}

func (f *fleet) close() error {
	if f == nil {
		return nil
	}
	var err error
	for _, link := range f.links {
		err = errors.Join(err, link.Close())
	}
	if f.api != nil {
		err = errors.Join(err, f.api.Close())
	}
	return err
}

// StartFleet adds two isolated node identities and the local substitute for
// the external tailnet daemon. Both nodes must still authenticate and report.
func StartFleet(ctx context.Context, rec journeys.Recorder) (*World, error) {
	return StartFleetProject(ctx, rec, nil)
}

// StartFleetProject joins both members to the controller running the supplied private project.
func StartFleetProject(ctx context.Context, rec journeys.Recorder, files map[string]string) (*World, error) {
	f := &fleet{links: map[string]*tailnet.Link{}}
	w, err := startWith(ctx, rec, os.Getenv, options{fleet: f, files: files})
	if err != nil {
		return nil, errors.Join(err, f.close())
	}
	return w, nil
}

// Socket is the private controller's session socket.
func (w *World) Socket() string { return sessionSocket() }

func (f *fleet) prepare(ctx context.Context, env []string) ([]launch, error) {
	if err := os.MkdirAll("/run/tailscale", 0700); err != nil {
		return nil, fmt.Errorf("tailnet runtime: %w", err)
	}
	if err := writeNew(membershipFile, []byte(rand.Text())); err != nil {
		return nil, err
	}
	names := map[string]string{"127.0.0.1": controllerName}
	for _, worker := range workers() {
		names[worker.ip] = worker.name
	}
	api, err := tailnet.Serve(
		ctx,
		"/run/tailscale/tailscaled.sock",
		names,
	)
	if err != nil {
		return nil, fmt.Errorf("tailnet: %w", err)
	}
	f.api = api
	unshare, err := exec.LookPath("unshare")
	if err != nil {
		return nil, fmt.Errorf("member namespaces: %w", err)
	}
	// The controller uses the same absolute checkout path on a remote member.
	if makeErr := os.MkdirAll(homeDir+"/.local/state/orrery/step-worktrees", 0700); makeErr != nil {
		return nil, fmt.Errorf("fleet step worktrees: %w", makeErr)
	}
	var members []launch
	for _, worker := range workers() {
		name := worker.name
		home := filepath.Join(workDir, name)
		runtime := filepath.Join("/run", name)
		for _, dir := range []string{home, runtime} {
			if mkErr := os.Mkdir(dir, 0700); mkErr != nil {
				return nil, fmt.Errorf("member directory: %w", mkErr)
			}
		}
		link, linkErr := tailnet.Forward(ctx, worker.ip, relay)
		if linkErr != nil {
			return nil, fmt.Errorf("forward worker: %w", linkErr)
		}
		f.links[name] = link
		members = append(members, launch{
			name: name,
			path: unshare,
			dir:  home,
			env: []string{
				"HOME=" + home,
				"XDG_RUNTIME_DIR=" + runtime,
				"PATH=" + envValue(env, "PATH"),
				"SHELL=" + shellPath,
			},
			args: []string{
				"--user",
				"--map-current-user",
				"--uts",
				"--keep-caps",
				"/bin/journey",
				"member",
				name,
				link.Address(),
			},
		})
	}
	return members, nil
}

// Partition disconnects a member without ending its node or holders.
func (w *World) Partition(host string) error {
	if w.fleet == nil || w.fleet.links[host] == nil {
		return fmt.Errorf("unknown member %q", host)
	}
	if err := w.fleet.links[host].Partition(); err != nil {
		return fmt.Errorf("partition: %w", err)
	}
	return nil
}

// Restore reopens the route. The member still has to reconnect.
func (w *World) Restore(host string) error {
	if w.fleet == nil || w.fleet.links[host] == nil {
		return fmt.Errorf("unknown member %q", host)
	}
	if err := w.fleet.links[host].Restore(); err != nil {
		return fmt.Errorf("restore: %w", err)
	}
	return nil
}

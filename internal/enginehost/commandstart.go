package enginehost

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"

	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/pools"
	"github.com/joshsymonds/orrery/internal/store"
)

// errCommandHostSide marks a refusal of a command run that is about the host it runs on: the caller's host is not
// known, dir is missing there, or its pool files declare no gate pool. RunCommand answers it FailedPrecondition, and
// every other refusal InvalidArgument. Each refusal matches ErrCommandRefused as well.
var errCommandHostSide = errors.New("command run refused by its host")

// Start queues a command run for caller that runs argv from dir on the caller's host, for at most limit, and returns
// its id, "c" and the row id. The run is stored with its own argv, the run argv commandArgv gives, the repository,
// host, dir, limit and caller, and launched on a context that outlives ctx. A refusal matches ErrCommandRefused, names
// its reason, and stores nothing. Nothing is chosen here: the run is on the caller's host, from dir as it stands.
func (c *CommandRuns) Start(
	ctx context.Context, caller string, argv []string, limit time.Duration, dir string,
) (string, error) {
	response, err := c.StartEstimated(ctx, caller, argv, limit, dir, nil)
	return response.GetId(), err
}

// StartEstimated persists the submission before launching, including on a cold or omitted request.
func (c *CommandRuns) StartEstimated(
	ctx context.Context,
	caller string,
	argv []string,
	limit time.Duration,
	dir string,
	estimate *fleetv1.FleetDimensions,
) (*v1.RunCommandResponse, error) {
	return c.submitCommand(
		ctx,
		caller,
		&v1.RunCommandRequest{Argv: argv, Limit: int64(limit / time.Second), Dir: dir, Estimate: estimate},
		limit,
		false, false,
	)
}

func (c *CommandRuns) submitCommand(
	ctx context.Context,
	caller string,
	req *v1.RunCommandRequest,
	limit time.Duration,
	notify, legacyWatch bool,
) (*v1.RunCommandResponse, error) {
	argv, dir, estimate := req.GetArgv(), req.GetDir(), req.GetEstimate()
	if c.cfg.Store == nil {
		return nil, fleet.ErrSignalsUnavailable
	}
	if !fleet.ValidSubmission(estimate) {
		return nil, fmt.Errorf("%w: invalid estimate", ErrCommandRefused)
	}
	if caller == "" {
		return nil, fmt.Errorf(
			"%w: orrery command run must run from a session orrery started, whose environment names it",
			ErrCommandRefused,
		)
	}
	if len(argv) == 0 {
		return nil, fmt.Errorf("%w: the command names no program: argv is empty", ErrCommandRefused)
	}
	if limit <= 0 {
		return nil, fmt.Errorf("%w: --limit S is required and there is no default", ErrCommandRefused)
	}
	if !filepath.IsAbs(dir) {
		return nil, fmt.Errorf("%w: dir %q is not absolute", ErrCommandRefused, dir)
	}
	hostName, host, err := c.callerHost(ctx, caller)
	if err != nil {
		return nil, err
	}
	if dirRefusal := requireDirOn(ctx, hostName, host, dir); dirRefusal != nil {
		return nil, dirRefusal
	}
	if reviewedArgv(argv) {
		return nil, fmt.Errorf("%w: reviewed checks require an authenticated session", ErrCommandRefused)
	}
	if poolRefusal := requireGatePool(ctx, hostName, host, dir, c.cfg.Environ); poolRefusal != nil {
		return nil, poolRefusal
	}
	run, repository, err := commandArgv(ctx, host, dir, argv)
	if err != nil {
		return nil, err
	}
	stored := store.CommandRun{
		Notify: notify, LegacyWatch: legacyWatch,
		Caller:     caller,
		Host:       hostName,
		Dir:        dir,
		Repository: repository,
		Argv:       slices.Clone(argv),
		Run:        run,
		Limit:      limit,
		State:      store.CommandQueued,
		Created:    c.cfg.Now(),
	}
	return c.reserveAndLaunch(ctx, stored, estimate)
}

func (c *CommandRuns) reserveAndLaunch(
	ctx context.Context,
	stored store.CommandRun,
	estimate *fleetv1.FleetDimensions,
) (*v1.RunCommandResponse, error) {
	var err error
	stored.Signal, err = c.commandSignal(ctx, stored, estimate)
	if err != nil {
		return nil, err
	}
	stored.Action, err = c.commandAction(ctx, stored)
	if err != nil {
		return nil, err
	}
	reservation, err := c.cfg.Store.ReserveCommand(ctx, stored)
	if err != nil {
		return nil, fmt.Errorf("record command run: %w", err)
	}
	if reservation.Launch {
		stored.ID = reservation.Physical
		launchCtx := context.WithoutCancel(ctx)
		go func() {
			if launchErr := c.launchRun(launchCtx, stored); launchErr != nil {
				c.cfg.Logger.ErrorContext(launchCtx, "launch command run", "id", stored.ID, "err", launchErr)
			}
		}()
	}
	return &v1.RunCommandResponse{
		Id:        commandRunID(reservation.ID),
		RequestId: commandRunID(reservation.Physical),
		Prior:     stored.Signal.Prior,
	}, nil
}

// callerHost returns the orrery name and the Host of the host the session caller names runs on: the host its step row
// names, or the host its epic is stored on when the row names none (see hostOfRecord). Active conversations run on their recorded host.
func (c *CommandRuns) callerHost(ctx context.Context, caller string) (string, hostexec.Host, error) {
	row, err := c.cfg.Store.Step(ctx, caller)
	switch {
	case errors.Is(err, store.ErrNoStep):
		session, lookupErr := activeConversation(ctx, c.cfg.Store, caller)
		if lookupErr == nil {
			host, hostErr := c.cfg.Hosts.Host(session.Host)
			if hostErr != nil {
				return "", nil, fmt.Errorf("command host of session: %w", hostErr)
			}
			return session.Host, host, nil
		}
		return "", nil, fmt.Errorf(
			"%w: %w: %s is no step orrery started and has no active conversation: %w",
			ErrCommandRefused, errCommandHostSide, caller, lookupErr,
		)
	case err != nil:
		return "", nil, fmt.Errorf("command run: read caller %s: %w", caller, err)
	}
	name, host, err := hostOfRecord(ctx, c.cfg.Store, c.cfg.Hosts, row.Epic, row.Host)
	if err != nil {
		return "", nil, fmt.Errorf("command run: host of caller %s: %w", caller, err)
	}
	return name, host, nil
}

// requireDirOn returns the refusal of a command run whose dir is missing on host, which is named hostName. Any other
// failure to stat dir is returned as an error.
func requireDirOn(ctx context.Context, hostName string, host hostexec.Host, dir string) error {
	_, err := host.Stat(ctx, dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("%w: %w: dir %s is missing on %s", ErrCommandRefused, errCommandHostSide, dir, hostName)
	case err != nil:
		return fmt.Errorf("command run: stat dir %s on %s: %w", dir, hostName, err)
	}
	return nil
}

// requireGatePool returns the refusal of a command run whose pool files on host declare no gate pool, the pool a
// command takes its member from (gates.DefaultPool). The pools are read as gateGrant reads them, from dir, with
// environ. The refusal names the project and machine pool files, and a pool file that does not load is refused with
// its cause.
func requireGatePool(
	ctx context.Context, hostName string, host hostexec.Host, dir string, environ []string,
) error {
	getenv := stepGetenv(environ)
	_, defs, err := pools.Load(ctx, host, dir, getenv)
	if err != nil {
		return fmt.Errorf(
			"%w: %w: the pool files of %s on %s do not load: %w",
			ErrCommandRefused, errCommandHostSide, dir, hostName, err,
		)
	}
	if slices.ContainsFunc(defs, func(p pools.Pool) bool { return p.Name == gates.DefaultPool }) {
		return nil
	}
	files, err := pools.Discover(ctx, host, dir, getenv)
	if err != nil {
		return fmt.Errorf("command run: pool files of %s on %s: %w", dir, hostName, err)
	}
	return fmt.Errorf(
		"%w: %w: no pool file on %s declares the %q pool a command takes its member from; "+
			"project pool file: %s; machine pool file: %s",
		ErrCommandRefused, errCommandHostSide, hostName, gates.DefaultPool,
		poolFileText(files.ProjectFile), poolFileText(files.MachineFile),
	)
}

// poolFileText returns the path of a pool file, or "no such file" when there is none.
func poolFileText(path string) string {
	if path == "" {
		return "no such file"
	}
	return path
}

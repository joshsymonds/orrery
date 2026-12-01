package fleetagent

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// unitPrefix starts the name of the transient unit that an UpdateOrrery's install runs in. The Work's id follows it.
const unitPrefix = "orrery-update-"

// unitActive and unitActivating are the states systemd reports for a unit that is running.
const (
	unitActive     = "active"
	unitActivating = "activating"
)

// unitFailed is the state systemd reports for a unit whose run failed.
const unitFailed = "failed"

// updateOrrery carries out the UpdateOrrery that id names, whose done file is at path. It returns the Result the Work
// answers with, and whether it answers at all. A target build that is the build this host runs needs no install, so the
// Work is answered at once. A target that names no build is never that build, so an install runs for it. Otherwise an
// install that has not started is started, and one that has started is checked on its unit, which answers once the
// unit has failed or ended. started is whether the done file marks an install that has started.
func updateOrrery(
	ctx context.Context, cfg Config, id string, update *fleetv1.UpdateOrrery, path string, started bool,
) (*fleetv1.Result, bool, error) {
	target := update.GetTargetBuild()
	switch {
	case target != "" && target == cfg.Build:
		return &fleetv1.Result{Id: id, Ok: true, Build: cfg.Build}, true, nil
	case started:
		return checkUpdate(ctx, cfg, id, target)
	default:
		return startUpdate(ctx, cfg, id, update, path)
	}
}

// startUpdate marks the install as started, by an empty done file that is written before anything runs, and then starts
// the install's argv in a transient unit. The install's switch restarts the agent, which is delivered the Work again,
// so no Result is answered yet. A unit that does not start answers a failed Result, since there is no install left to
// wait on, and the install is not run again.
func startUpdate(
	ctx context.Context, cfg Config, id string, update *fleetv1.UpdateOrrery, path string,
) (*fleetv1.Result, bool, error) {
	if err := writeDone(path, nil); err != nil {
		return nil, false, err
	}
	unit := unitPrefix + id
	if err := cfg.RunUnit(ctx, unit, update.GetArgv()); err != nil {
		result := &fleetv1.Result{
			Id:     id,
			Build:  cfg.Build,
			Detail: fmt.Sprintf("unit %s did not start: %v", unit, err),
		}
		return result, true, nil
	}
	return nil, false, nil
}

// checkUpdate answers an install that has started from the state of its unit, whose target build is target. A unit that
// is running answers nothing, and nothing is run again: the agent checks the unit again while its stream stays open. A
// failed unit answers a failed Result that names the state. Any other state means the install has ended, and the Result
// is ok only when the agent runs target. Otherwise its detail names the unit, says the install ended, and names the
// build the host runs and the target.
func checkUpdate(ctx context.Context, cfg Config, id, target string) (*fleetv1.Result, bool, error) {
	unit := unitPrefix + id
	state, err := cfg.UnitState(ctx, unit)
	if err != nil {
		return nil, false, fmt.Errorf("fleetagent: read the state of unit %s: %w", unit, err)
	}
	switch state {
	case unitActive, unitActivating:
		return nil, false, nil
	case unitFailed:
		return &fleetv1.Result{Id: id, Build: cfg.Build, Detail: fmt.Sprintf("unit %s is %s", unit, state)}, true, nil
	}
	result := &fleetv1.Result{Id: id, Ok: cfg.Build != "" && cfg.Build == target, Build: cfg.Build}
	if !result.Ok {
		result.Detail = fmt.Sprintf(
			"unit %s has ended: the install ended while this host runs build %q, and the target is %q",
			unit, cfg.Build, target)
	}
	return result, true, nil
}

// SystemdRunUnit returns the RunUnit that runs argv as the transient systemd user unit named unit, with --collect,
// through the systemd-run at scope, or the systemd-run on PATH when scope is empty.
func SystemdRunUnit(scope string) func(ctx context.Context, unit string, argv []string) error {
	return func(ctx context.Context, unit string, argv []string) error {
		run, err := systemdRun(scope)
		if err != nil {
			return err
		}
		args := append([]string{"--user", "--unit", unit, "--collect", "--"}, argv...)
		//nolint:gosec // G204: argv is the install the controller queued for this host, which runs as a unit by design.
		out, err := exec.CommandContext(ctx, run, args...).CombinedOutput()
		if err != nil {
			return fmt.Errorf("systemd-run of unit %s: %w: %s", unit, err, strings.TrimSpace(string(out)))
		}
		return nil
	}
}

// SystemdUnitState returns the UnitState that reads the ActiveState of the systemd user unit named unit, with the
// systemctl beside the systemd-run at scope, or the systemd-run on PATH when scope is empty.
func SystemdUnitState(scope string) func(ctx context.Context, unit string) (string, error) {
	return func(ctx context.Context, unit string) (string, error) {
		run, err := systemdRun(scope)
		if err != nil {
			return "", err
		}
		ctl := filepath.Join(filepath.Dir(run), "systemctl")
		//nolint:gosec // G204: the systemctl beside systemd-run, asked about a unit the agent named itself.
		out, err := exec.CommandContext(ctx, ctl, "--user", "show", "--property=ActiveState", "--value", unit).Output()
		if err != nil {
			return "", fmt.Errorf("fleetagent: systemctl show of unit %s: %w", unit, err)
		}
		return strings.TrimSpace(string(out)), nil
	}
}

// systemdRun returns the systemd-run that starts the units: scope when it is set, or else the one on PATH.
func systemdRun(scope string) (string, error) {
	if scope != "" {
		return scope, nil
	}
	path, err := exec.LookPath("systemd-run")
	if err != nil {
		return "", fmt.Errorf("fleetagent: find systemd-run: %w", err)
	}
	return path, nil
}

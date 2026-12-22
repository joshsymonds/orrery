package enginehost

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/gates"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/store"
)

// checkAssignment refuses a direct assignment the Engineer could not start on,
// before its execution exists. row is the prepared execution, so the gate and
// candidate resolve on the host, checkout and base the work will use. Those
// refusals return together, so the Director can correct them in one revision.
func (s *epicService) checkAssignment(
	ctx context.Context, spec *enginev1.EpicContract, row store.ChangeRow, getenv func(string) string,
) error {
	if spec.GetAssignment() == nil {
		return nil
	}
	if err := store.CheckAssignment(spec); err != nil {
		return refuseEpic(connect.CodeInvalidArgument, err.Error())
	}
	host, err := resolveHost(s.hosts, row.Host)
	if err != nil {
		return epicStoreError(err)
	}
	profiles, err := roles.Read(getenv)
	if err != nil {
		return refuseEpic(connect.CodeFailedPrecondition, "assignment writer profiles: "+err.Error())
	}
	err = errors.Join(
		assignmentRoles(profiles, spec),
		assignmentGate(ctx, host, spec, row),
		assignmentCandidate(ctx, host, spec.GetAssignment().GetCandidate(), row),
	)
	if err != nil {
		return refuseEpic(connect.CodeInvalidArgument, err.Error())
	}
	return nil
}

func assignmentRoles(profiles roles.File, spec *enginev1.EpicContract) error {
	var refusals []error
	if _, err := profiles.Writer(spec.GetAssignment().GetWriter()); err != nil {
		refusals = append(refusals, fmt.Errorf(
			"assignment.writer: %w; eligible writers:\n%s", err, strings.Join(profiles.WriterLines(), "\n"),
		))
	}
	for i, requirement := range spec.GetRequirements() {
		judge := requirement.GetItem().GetJudge()
		if judge == "" {
			continue
		}
		if _, err := profiles.Get(judge); err != nil {
			refusals = append(refusals, fmt.Errorf("requirements[%d].item.judge: %w", i, err))
		}
	}
	return errors.Join(refusals...)
}

func assignmentGate(
	ctx context.Context, host hostexec.Host, spec *enginev1.EpicContract, row store.ChangeRow,
) error {
	defined, err := checkEpicGates(spec.GetGates())
	if err != nil {
		return err
	}
	name := spec.GetAssignment().GetGate()
	resolved, err := gates.ResolveAtBase(ctx, host, name, defined, row.Repository, row.Base)
	if err != nil {
		return fmt.Errorf("assignment.gate: %w", err)
	}
	if resolved.Agent != "" {
		return fmt.Errorf("assignment.gate: %q is an agent gate, not a command gate", name)
	}
	return nil
}

// assignmentCandidate fetches a pushed commit the checkout has not seen, as
// base resolution does, then requires work built on the accepted base.
func assignmentCandidate(ctx context.Context, host hostexec.Host, candidate string, row store.ChangeRow) error {
	if candidate == "" {
		return nil
	}
	unavailable := errors.New("assignment.candidate must name a different, available full commit")
	if err := fetchMissingRevision(ctx, host, row.Repository, candidate); err != nil {
		return fmt.Errorf("%w: %w", unavailable, err)
	}
	resolved, err := stepGitResolve(ctx, host, row.Repository, candidate)
	if err != nil || resolved != candidate || resolved == row.Base {
		return unavailable
	}
	base, err := stepGit(ctx, host, row.Repository, "merge-base", row.Base, resolved)
	if err != nil || base != row.Base {
		return errors.New("assignment.candidate must descend from the accepted base")
	}
	return nil
}

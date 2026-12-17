package main

import (
	"context"
	"fmt"
	"reflect"
	"slices"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/gates"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/testreport"
)

func projectGates(
	ctx context.Context,
	host hostexec.Host,
	agreement store.FleetAgreement,
) ([]gates.Gate, map[string]testreport.Declaration, error) {
	data, err := enginehost.FleetProjectFile(ctx, host, agreement.Repository, agreement.Code)
	if err != nil {
		return nil, nil, fmt.Errorf("read accepted project: %w", err)
	}
	const file = ".orrery/project.toml"
	done, err := gates.ParseProject(file, data)
	if err != nil {
		return nil, nil, fmt.Errorf("read accepted Done gates: %w", err)
	}
	reports, err := testreport.Declared(file, data)
	if err != nil {
		return nil, nil, fmt.Errorf("read accepted reports: %w", err)
	}
	return done, reports, nil
}

func selectDisclosure(
	ctx context.Context,
	host hostexec.Host,
	agreement store.FleetAgreement,
	project fi.Project,
	manifest *fleet.Declaration,
	tools fi.ToolManifest,
) (fi.Project, []fleet.Profile, error) {
	if len(tools.Transfer) == 0 {
		return approvedProfiles(project, manifest, agreement.Commands)
	}
	done, reports, err := projectGates(ctx, host, agreement)
	if err != nil {
		return fi.Project{}, nil, err
	}
	project.Revisions = map[string]string{agreement.Change: agreement.Code}
	commands := slices.Concat(agreement.Commands, agreement.Evidence)
	for _, gate := range done {
		if len(gate.Argv) > 0 {
			commands = append(commands, gate.Argv)
		}
	}
	// Index the release's reportless selectors for native callers that arrive
	// after startup. A selector alone cannot pass currentProducer.
	section, err := fi.DecodeTransfer(tools.Transfer)
	if err != nil {
		return fi.Project{}, nil, fmt.Errorf("decode release rules: %w", err)
	}
	for _, r := range section.Rules {
		if r.Report == "" {
			commands = append(commands, r.Argv)
		}
	}
	selected, profiles, err := approvedProfiles(project, manifest, commands)
	if err != nil {
		return fi.Project{}, nil, err
	}
	var allowed []fleet.Profile
	for i, rule := range selected.Rules {
		profile := profiles[i]
		if err := bindReport(&rule, done, reports); err != nil {
			return fi.Project{}, nil, err
		}
		pins := &fv.FleetPins{
			Profile:    rule.Profile,
			ToolEntry:  profile.Toolchain.Entry,
			LockSha256: profile.Toolchain.LockSHA256,
		}
		ceiling, selectErr := tools.SelectTransfer(pins, rule.Argv, rule.Report)
		if selectErr != nil {
			continue
		}
		rule.Transfer = &ceiling
		rule.Limits.Outputs = ceiling.Outputs
		rule.Limits.Tools, err = tools.Select(pins)
		if err != nil {
			return fi.Project{}, nil, fmt.Errorf("select released tools: %w", err)
		}
		project.Rules = append(project.Rules, rule)
		allowed = append(allowed, profile)
	}
	if len(allowed) == 0 {
		return fi.Project{}, nil, fmt.Errorf(
			"select approved vector, lock and report from fleet-disclosure: %w",
			fi.ErrApprovalAbsent,
		)
	}
	return project, allowed, nil
}

func bindReport(rule *fi.Rule, done []gates.Gate, reports map[string]testreport.Declaration) error {
	for _, gate := range done {
		if !slices.Equal(gate.Argv, rule.Argv) {
			continue
		}
		report := reports[gate.Name].Path
		if rule.Done && report != rule.Report {
			return fi.ErrApprovalStale
		}
		rule.Report, rule.Done = report, true
	}
	return nil
}

// currentProducer reports whether the agreement of the producer's change authorizes the work's argv. An ordinary capture
// needs its argv in the agreement's evidence vectors. A reviewed reporter subcommand is no evidence vector: it is
// authorized only when the reviewed original approved that exact argv and the released rule carries the reviewed roles.
func currentProducer(agreement store.FleetAgreement, change string, work fi.Work, reviewed []string) bool {
	if agreement.Change != change {
		return false
	}
	vectors := agreement.Commands
	switch work.Request.Keys[0].Kind {
	case fv.FleetWorkKind_FLEET_WORK_KIND_COMMAND:
		vectors = agreement.Native
	case fv.FleetWorkKind_FLEET_WORK_KIND_CAPTURE, fv.FleetWorkKind_FLEET_WORK_KIND_EVIDENCE_RUN:
		if reviewed != nil && work.Rule.Transfer != nil && work.Rule.Transfer.Reviewed != nil {
			return slices.Equal(reviewed, work.Binding.Argv)
		}
		vectors = agreement.Evidence
	case fv.FleetWorkKind_FLEET_WORK_KIND_GATE, fv.FleetWorkKind_FLEET_WORK_KIND_REPRODUCTION:
		// Project Done gates have already been joined to this release selector.
		if work.Rule.Done {
			return true
		}
	default:
		return false
	}
	return slices.ContainsFunc(vectors, func(argv []string) bool { return slices.Equal(argv, work.Binding.Argv) })
}

func (p *productionReaders) occurrenceLimits(
	ctx context.Context,
	host hostexec.Host,
	origin fleet.Authority,
	work fi.Work,
	policy servicePolicy,
	original []byte,
) (fi.Limits, error) {
	if work.Rule.Transfer == nil {
		return work.Rule.Limits, nil
	}
	change, reviewed, err := enginehost.FleetProducerChange(ctx, p.state.FleetInstallation, original, work.Binding)
	if err != nil {
		return fi.Limits{}, fmt.Errorf("read original caller: %w", err)
	}
	agreements, _, err := p.state.Store.FleetAgreements(ctx)
	if err != nil {
		return fi.Limits{}, fmt.Errorf("reopen accepted agreements: %w", err)
	}
	installed, err := policy.Project(origin, work.Binding.Selection.Repository)
	if err != nil {
		return fi.Limits{}, fmt.Errorf("check enrolled revision: %w", err)
	}
	reader := p.runtime
	reader.Release = p.connections.Release
	tools, err := reader.ReleasedTools(ctx, p.accepted.Runtime.Commit, work.Request.Pins)
	if err != nil {
		return fi.Limits{}, fmt.Errorf("reopen fleet-disclosure: %w", err)
	}
	if err = p.verifySelection(ctx, agreements, origin, tools, work, change, reviewed, installed); err != nil {
		return fi.Limits{}, fmt.Errorf(
			"authorize %s from accepted delivery, project gates, evidence or active native caller: %w",
			work.Rule.Profile,
			err,
		)
	}
	limits, err := work.Disclosure(ctx, fleet.OnOrigin(host), *work.Rule.Transfer)
	if err != nil {
		return fi.Limits{}, fmt.Errorf("derive %s source and comparison: %w", work.Rule.Profile, err)
	}
	return limits, nil
}

func (p *productionReaders) verifySelection(
	ctx context.Context,
	agreements []store.FleetAgreement,
	origin fleet.Authority,
	tools fi.ToolManifest,
	work fi.Work,
	change string,
	reviewed []string,
	installed fi.Project,
) error {
	var current *verifiedProject
	var authorized bool
	for _, input := range agreements {
		if input.Host != origin.Name || input.Repository != work.Binding.Selection.Repository {
			continue
		}
		project, profiles, err := p.project(ctx, origin, input, tools)
		if err != nil {
			if input.Change == change {
				return err
			}
			continue
		}
		if current == nil {
			current = &verifiedProject{project, profiles}
		} else if !current.merge(project, profiles) {
			return fi.ErrApprovalStale
		}
		if !currentProducer(input, change, work, reviewed) {
			continue
		}
		if err := verifySelectedRule(project, installed, input, work); err != nil {
			return err
		}
		authorized = true
	}
	if !authorized {
		return fi.ErrApprovalAbsent
	}
	return nil
}

func verifySelectedRule(project, installed fi.Project, input store.FleetAgreement, work fi.Work) error {
	rule, err := project.Select(work.Binding.Argv)
	if err != nil || installed.Revisions[input.Change] != input.Code || project.Release != installed.Release ||
		!reflect.DeepEqual(rule, work.Rule) || project.Source != work.Binding.Selection.RequiredSource ||
		project.DeclarationSHA256 != work.Request.Pins.Declaration.GetSha256() ||
		project.Release.Commit != work.Binding.Selection.InstalledCommit {
		return fi.ErrApprovalStale
	}
	return nil
}

// Reopen the actual member commitments before projecting a grant. Preparation
// never carries a previously produced closure.
func (s occurrenceStore) checkScope(
	ctx context.Context,
	work fi.Work,
	job Occurrence,
	scope fi.Scope,
	preparing bool,
) error {
	if work.Rule.Transfer == nil {
		return nil
	}
	if !reflect.DeepEqual(scope.Outputs, job.Limits.Outputs) || len(scope.Devices) != 0 {
		return fi.ErrApprovalStale
	}
	pins := scope.Objects
	if !preparing {
		p := s.readers
		reader := p.runtime
		reader.Release = p.connections.Release
		tools, err := reader.ReleasedTools(ctx, p.accepted.Runtime.Commit, work.Request.Pins)
		if err != nil {
			return fmt.Errorf("reopen transfer members: %w", err)
		}
		if len(pins) < len(tools.Members) {
			return fi.ErrApprovalAbsent
		}
		for i, member := range tools.Members {
			member.Commit = work.Binding.Selection.CodeCommit
			if pins[i] != member {
				return fi.ErrApprovalStale
			}
		}
		pins = pins[len(tools.Members):]
	}
	if !slices.Equal(pins, job.Limits.Objects) {
		return fi.ErrApprovalStale
	}
	return nil
}

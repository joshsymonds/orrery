package enginehost

import (
	"context"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// outputs derives the approved outputs of a reserved managed projectExchange check. The approved layout is the mapping the
// verified installed release gives the origin's authenticated required profile, and nothing is guessed from the check. The
// origin names the host and the required profile; the candidate's pinned declaration must match the reserved argv, and the
// mapping must agree with that declaration's paths, return mode and limit. The ledger names the selected members, and each must
// be a valid member name. Every file the check keeps must be an approved output. A profile the release maps to no reviewed
// roles approves nothing, and nothing is prepared or read from a worktree.
func (p ReviewedProducer) outputs(ctx context.Context, check *physicalCheck) ([]fleettransport.ReviewedOutput, error) {
	row := check.capture.row
	if row == nil || check.spec.exchange == nil {
		return nil, ErrReviewedAuthority
	}
	origin, host, name, err := p.approvedOrigin(ctx, check, row.Repository)
	if err != nil {
		return nil, err
	}
	// With no authenticated required profile there is no pinned declaration and no reviewed mapping. Nothing is approved, so the
	// reservation carries no outputs and any managed return refuses in mapReviewedReturn.
	required := ""
	if origin.Required != nil {
		required = origin.Required(row.Argv)
	}
	if required == "" {
		return nil, nil
	}
	// A profile the verified release maps to no reviewed roles has nothing to approve, so the reservation is refused.
	mapping := origin.ReviewedOutputs[required]
	if len(mapping) == 0 {
		return nil, ErrReviewedAuthority
	}
	sel := origin.inputs(row.Repository, row.Commit, fleet.Checkout{Host: name, Directory: check.dir}).Selection
	sel.RequiredProfile = required
	resolved, err := fleet.OnOrigin(host).Resolve(ctx, sel)
	if err != nil {
		return nil, fmt.Errorf("read pinned declaration: %w", err)
	}
	profile, err := matchingProfile(resolved.Manifest, &sel, row.Argv)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrReviewedAuthority, err)
	}
	err = reviewedApproved(check, mapping, profile)
	if err != nil {
		return nil, err
	}
	return slices.Clone(mapping), nil
}

// approvedOrigin reads the origin the reserved check runs on, through the host its capture names. The trusted installation
// gives the origin, its host and the name of the captured host.
func (p ReviewedProducer) approvedOrigin(
	ctx context.Context,
	check *physicalCheck,
	repo string,
) (FleetOrigin, hostexec.Host, string, error) {
	scope := check.work.Source.Inputs.Receiver.GetScope()
	captures := p.Physical.Captures
	field, err := recordHost(check.spec.AfterRelease, captures.controller)
	if err != nil {
		return FleetOrigin{}, nil, "", err
	}
	_, name, _, err := captures.captureOn(ctx, scope.GetChange(), field)
	if err != nil {
		return FleetOrigin{}, nil, "", err
	}
	trusted := &workAuthority{
		FleetInstallation: FleetInstallation{Hosts: captures.hosts, Controller: captures.controller},
		origins:           p.Origins,
	}
	origin, host, err := trusted.origin(ctx, name, repo)
	if err != nil {
		return FleetOrigin{}, nil, "", err
	}
	return origin, host, name, nil
}

// reviewedApproved checks that the reviewed mapping agrees with the pinned profile: the layout is exactly the reviewed one, the
// report the check names is the result, and every file the check keeps, for the members the ledger selected, is an approved
// output.
func reviewedApproved(check *physicalCheck, mapping []fleettransport.ReviewedOutput, profile fleet.Profile) error {
	result, err := reviewedLayout(mapping, profile)
	if err != nil {
		return err
	}
	if check.spec.Report.Path != "" && check.spec.Report.Path != path.Join(profile.Tree, result) {
		return ErrReviewedAuthority
	}
	kept := make(map[string]bool, len(mapping))
	for _, out := range mapping {
		kept[path.Join(profile.Tree, out.Path)] = true
	}
	selected := check.work.Source.Execution.GetMembers()
	err = reviewedMembers(selected)
	if err != nil {
		return err
	}
	requested, err := check.spec.outputs(selected)
	if err != nil {
		return err
	}
	for _, file := range requested {
		if !kept[file] {
			return ErrReviewedAuthority
		}
	}
	return nil
}

// reviewedMembers checks the ledger's selected members: each must be a valid member name, and no name is selected twice.
func reviewedMembers(selected []string) error {
	seen := make(map[string]bool, len(selected))
	for _, id := range selected {
		if !validReviewedMember(id) || seen[id] {
			return ErrReviewedAuthority
		}
		seen[id] = true
	}
	return nil
}

// reviewedLayout checks that the release's mapping for a profile is exactly the reviewed layout the profile declares. The
// profile must return its outputs with a positive limit, and every mapped output must be one of its declared paths at that
// limit. Exactly one output is the result, returned to the reviewer. Each other returned output is a member artifact under the
// members directory, and exactly one output is the local diagnostic, which is never returned. A private name is used once.
// It returns the tree-relative path of the result.
func reviewedLayout(mapping []fleettransport.ReviewedOutput, profile fleet.Profile) (string, error) {
	policy := profile.Outputs
	if policy.Return != fleet.DeliveryReturn || policy.MaxBytes <= 0 {
		return "", ErrReviewedAuthority
	}
	paths, privates := make(map[string]bool, len(mapping)), make(map[string]bool, len(mapping))
	result, results, diagnostics := "", 0, 0
	for _, out := range mapping {
		if !reviewedEntryFresh(out, policy, paths, privates) {
			return "", ErrReviewedAuthority
		}
		paths[out.Path], privates[out.Private] = true, true
		switch reviewedRoleOf(out) {
		case outputResult:
			result, results = out.Path, results+1
		case outputDiagnostic:
			diagnostics++
		case outputMember:
		default:
			return "", ErrReviewedAuthority
		}
	}
	if results != 1 || diagnostics != 1 {
		return "", ErrReviewedAuthority
	}
	return result, nil
}

// reviewedEntryFresh reports whether out names a path the profile declares at its limit, and whose path and private name no
// earlier output of the mapping has used.
func reviewedEntryFresh(out fleettransport.ReviewedOutput, policy fleet.Outputs, paths, privates map[string]bool) bool {
	return out.Path != "" && !paths[out.Path] && !privates[out.Private] &&
		slices.Contains(policy.Paths, out.Path) && out.MaxBytes == policy.MaxBytes
}

// outputRole is the part an approved output plays in a reviewed return.
type outputRole int

const (
	outputNone outputRole = iota
	outputResult
	outputMember
	outputDiagnostic
)

// reviewedRoleOf classifies an output by its private name and delivery: the result is returned to the reviewer, a member is a
// returned artifact beneath the members directory, and the diagnostic is that directory's local artifact.
func reviewedRoleOf(out fleettransport.ReviewedOutput) outputRole {
	name, isMember := strings.CutPrefix(out.Private, reviewedMembersPrefix)
	switch {
	case out.Private == reviewedResultPrivate && out.Delivery == wire.Delivery_DELIVERY_RETURN:
		return outputResult
	case isMember && validReviewedMember(name) && out.Delivery == wire.Delivery_DELIVERY_RETURN:
		return outputMember
	case isMember && validReviewedMember(name) && out.Delivery == wire.Delivery_DELIVERY_LOCAL:
		return outputDiagnostic
	}
	return outputNone
}

// validReviewedMember reports whether id can name one private member file beneath the members directory.
func validReviewedMember(id string) bool {
	return fs.ValidPath(id) && id != "." && !strings.Contains(id, "/")
}

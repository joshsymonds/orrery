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
	scope := check.work.Source.Inputs.Receiver.GetScope()
	captures := p.Physical.Captures
	field, err := recordHost(check.spec.AfterRelease, captures.controller)
	if err != nil {
		return nil, err
	}
	_, name, _, err := captures.captureOn(ctx, scope.GetChange(), field)
	if err != nil {
		return nil, err
	}
	trusted := &workAuthority{
		FleetInstallation: FleetInstallation{Hosts: captures.hosts, Controller: captures.controller},
		origins:           p.Origins,
	}
	origin, host, err := trusted.origin(ctx, name, row.Repository)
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
	result, err := reviewedLayout(mapping, profile)
	if err != nil {
		return nil, err
	}
	if check.spec.Report.Path != "" && check.spec.Report.Path != path.Join(profile.Tree, result) {
		return nil, ErrReviewedAuthority
	}
	kept := make(map[string]bool, len(mapping))
	for _, out := range mapping {
		kept[path.Join(profile.Tree, out.Path)] = true
	}
	selected := check.work.Source.Execution.GetMembers()
	seen := make(map[string]bool, len(selected))
	for _, id := range selected {
		if !validReviewedMember(id) || seen[id] {
			return nil, ErrReviewedAuthority
		}
		seen[id] = true
	}
	requested, err := check.spec.outputs(selected)
	if err != nil {
		return nil, err
	}
	for _, file := range requested {
		if !kept[file] {
			return nil, ErrReviewedAuthority
		}
	}
	return slices.Clone(mapping), nil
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
		if out.Path == "" || paths[out.Path] || privates[out.Private] || !slices.Contains(policy.Paths, out.Path) ||
			out.MaxBytes != policy.MaxBytes {
			return "", ErrReviewedAuthority
		}
		paths[out.Path], privates[out.Private] = true, true
		name, isMember := strings.CutPrefix(out.Private, reviewedMembersPrefix)
		switch {
		case out.Private == reviewedResultPrivate && out.Delivery == wire.Delivery_DELIVERY_RETURN:
			result, results = out.Path, results+1
		case isMember && validReviewedMember(name) && out.Delivery == wire.Delivery_DELIVERY_RETURN:
		case isMember && validReviewedMember(name) && out.Delivery == wire.Delivery_DELIVERY_LOCAL:
			diagnostics++
		default:
			return "", ErrReviewedAuthority
		}
	}
	if results != 1 || diagnostics != 1 {
		return "", ErrReviewedAuthority
	}
	return result, nil
}

// validReviewedMember reports whether id can name one private member file beneath the members directory.
func validReviewedMember(id string) bool {
	return fs.ValidPath(id) && id != "." && !strings.Contains(id, "/")
}

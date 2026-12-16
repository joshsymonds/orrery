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
	"github.com/joshsymonds/orrery/internal/proof"
)

// outputs derives the approved outputs of a reserved managed projectExchange check. Every fact comes from trusted installation
// or the ledger: the origin names the host, the authenticated required profile and the report role; the candidate's pinned
// declaration gives the profile the reserved argv runs under; the ledger names the selected members; and the check names the
// files it keeps. The report maps to the private result file and each selected member to its own member file. A file the check
// keeps that is neither the report nor a selected member's artifact has no private layout, so the reopen refuses it. A profile
// path the check does not keep is not approved, so nothing can return it. The declared dump policy names no file here, because no
// trusted fact marks a file as a dump, and a dump is never treated as a member. Nothing is prepared or read from a worktree.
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
	// With no authenticated required profile there is no pinned declaration and no report role. Nothing is approved, so the
	// reservation carries no outputs and any managed return refuses in mapReviewedReturn.
	required := ""
	if origin.Required != nil {
		required = origin.Required(row.Argv)
	}
	if required == "" {
		return nil, nil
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
	policy := profile.Outputs
	report, reported := origin.Reports[required]
	if !reported || report == "" || !slices.Contains(policy.Paths, report) || policy.Return != fleet.DeliveryReturn ||
		policy.MaxBytes <= 0 {
		return nil, ErrReviewedAuthority
	}
	if check.spec.Report.Path != "" && check.spec.Report.Path != path.Join(profile.Tree, report) {
		return nil, ErrReviewedAuthority
	}
	approved := []fleettransport.ReviewedOutput{reviewedOutput(report, reviewedResultPrivate, policy)}
	kept := map[string]bool{path.Join(profile.Tree, report): true}
	selected := check.work.Source.Execution.GetMembers()
	seen := make(map[string]bool, len(selected))
	for _, id := range selected {
		if !validReviewedMember(id) || seen[id] {
			return nil, ErrReviewedAuthority
		}
		seen[id] = true
		member, ok := reviewedDeclaredMember(check.spec.Members, id)
		if !ok {
			return nil, ErrReviewedAuthority
		}
		if len(member.Artifacts) == 0 {
			continue
		}
		if len(member.Artifacts) != 1 {
			return nil, ErrReviewedAuthority
		}
		artifact := member.Artifacts[0]
		output, ok := profileOutput(profile, artifact)
		if !ok || kept[artifact] {
			return nil, ErrReviewedAuthority
		}
		kept[artifact] = true
		approved = append(approved, reviewedOutput(output, reviewedMembersPrefix+id, policy))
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
	return approved, nil
}

// reviewedOutput is one approved return. Every approved output is required: the check keeps it, so its absence is an
// integrity failure, as the local exchange would treat it.
func reviewedOutput(name, private string, policy fleet.Outputs) fleettransport.ReviewedOutput {
	return fleettransport.ReviewedOutput{
		Path:     name,
		Required: true,
		Delivery: wire.Delivery_DELIVERY_RETURN,
		Private:  private,
		MaxBytes: policy.MaxBytes,
	}
}

// profileOutput returns the tree-relative profile path whose repository path is artifact.
func profileOutput(profile fleet.Profile, artifact string) (string, bool) {
	for _, name := range profile.Outputs.Paths {
		if path.Join(profile.Tree, name) == artifact {
			return name, true
		}
	}
	return "", false
}

// reviewedDeclaredMember returns the declared member with id.
func reviewedDeclaredMember(members []proof.Member, id string) (proof.Member, bool) {
	for _, member := range members {
		if member.ID == id {
			return member, true
		}
	}
	return proof.Member{}, false
}

// validReviewedMember reports whether id can name one private member file beneath the members directory.
func validReviewedMember(id string) bool {
	return fs.ValidPath(id) && id != "." && !strings.Contains(id, "/")
}

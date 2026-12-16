package fleetinstall

import (
	"path"
	"slices"

	"github.com/joshsymonds/orrery/internal/fleet"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// Private names mirror the installed reviewed layout: the result file and the member directory.
const (
	reviewedResultPrivate = "result.json"
	reviewedMembersPrefix = "members/"
)

// ReviewedRoles is the authenticated reviewed return of a reportless rule. Every declared path is exactly one of: the
// result, a member returned to the reviewer, or the diagnostic that stays local. Roles are read from this explicit
// release section only, never inferred from names or order. Report stays empty for such a rule.
type ReviewedRoles struct {
	Result     string
	Members    []string
	Diagnostic string
}

// valid requires the roles to cover the declared paths exactly, without ambiguity, and every return to be a return.
func (r ReviewedRoles) valid(out fleet.Outputs) bool {
	if out.Return != fleet.DeliveryReturn || r.Result == "" || r.Diagnostic == "" || len(r.Members) == 0 ||
		!logicalPath(r.Result) || !logicalPath(r.Diagnostic) || r.Result == r.Diagnostic ||
		!slices.Contains(out.Paths, r.Result) || !slices.Contains(out.Paths, r.Diagnostic) ||
		len(out.Paths) != len(r.Members)+2 {
		return false
	}
	// Each private member name is the path's base, which must be unique among the members and the diagnostic.
	privates := []string{path.Base(r.Diagnostic)}
	for i, member := range r.Members {
		if !logicalPath(member) || member == r.Result || member == r.Diagnostic ||
			!slices.Contains(out.Paths, member) || slices.Contains(r.Members[:i], member) {
			return false
		}
		privates = append(privates, path.Base(member))
	}
	for i, name := range privates {
		if slices.Contains(privates[:i], name) {
			return false
		}
	}
	return true
}

// ReviewedOutputs returns the reviewed mapping of a valid rule with roles, and nil for a legacy rule. Each output is
// bounded by the rule's own limit. The diagnostic is declared but never returned.
func (r TransferRule) ReviewedOutputs() ([]ft.ReviewedOutput, error) {
	if r.Reviewed == nil {
		return nil, nil
	}
	if !r.valid() || !r.Reviewed.valid(r.Outputs) {
		return nil, ErrApprovalStale
	}
	limit := r.Outputs.MaxBytes
	outputs := []ft.ReviewedOutput{{
		Path: r.Reviewed.Result, Required: true, Delivery: wire.Delivery_DELIVERY_RETURN,
		Private: reviewedResultPrivate, MaxBytes: limit,
	}}
	for _, member := range r.Reviewed.Members {
		outputs = append(outputs, ft.ReviewedOutput{
			Path: member, Delivery: wire.Delivery_DELIVERY_RETURN,
			Private: reviewedMembersPrefix + path.Base(member), MaxBytes: limit,
		})
	}
	return append(outputs, ft.ReviewedOutput{
		Path: r.Reviewed.Diagnostic, Delivery: wire.Delivery_DELIVERY_LOCAL,
		Private: reviewedMembersPrefix + path.Base(r.Reviewed.Diagnostic), MaxBytes: limit,
	}), nil
}

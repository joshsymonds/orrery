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
	return r.validMembers(out) && r.distinctPrivates()
}

// validMembers requires every member to be a declared, logical path of its own: neither the result nor the diagnostic, and
// named once.
func (r ReviewedRoles) validMembers(out fleet.Outputs) bool {
	for i, member := range r.Members {
		if !logicalPath(member) || member == r.Result || member == r.Diagnostic ||
			!slices.Contains(out.Paths, member) || slices.Contains(r.Members[:i], member) {
			return false
		}
	}
	return true
}

// distinctPrivates requires each private member name, the path's base, to be unique among the members and the diagnostic.
func (r ReviewedRoles) distinctPrivates() bool {
	privates := make([]string, 0, 1+len(r.Members))
	privates = append(privates, path.Base(r.Diagnostic))
	for _, member := range r.Members {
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

// ReviewedWithin is the local ceiling check. Every approved output must be one the released rule's own mapping already
// allows for the exact selection: the same path, required flag, delivery and private member, with no more bytes. Every
// output the released rule requires must also be approved, so a mapping cannot drop the result. An absent ceiling, an
// empty approval or a repeated path is never within it.
func ReviewedWithin(ceiling, approved []ft.ReviewedOutput) error {
	if len(ceiling) == 0 || len(approved) == 0 {
		return ErrApprovalAbsent
	}
	for i, out := range approved {
		if slices.ContainsFunc(approved[:i], func(o ft.ReviewedOutput) bool { return o.Path == out.Path }) {
			return ErrApprovalStale
		}
		if !slices.ContainsFunc(ceiling, func(c ft.ReviewedOutput) bool {
			return c.Path == out.Path && c.Required == out.Required && c.Delivery == out.Delivery &&
				c.Private == out.Private && out.MaxBytes > 0 && out.MaxBytes <= c.MaxBytes
		}) {
			return ErrApprovalStale
		}
	}
	for _, c := range ceiling {
		if c.Required && !slices.ContainsFunc(approved, func(o ft.ReviewedOutput) bool { return o.Path == c.Path }) {
			return ErrApprovalStale
		}
	}
	return nil
}

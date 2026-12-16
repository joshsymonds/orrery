package enginehost

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// reviewedSourceBuilder is the one builder method the binding producer uses: the reviewed tree of a revision that is the
// pinned candidate or an earlier comparison base. The builder decides that; the producer only asks for the reviewed base.
type reviewedSourceBuilder interface {
	ReviewedSource(context.Context, ft.Execution, ft.Access, string) (ft.ReviewedSource, error)
}

// ReopenReviewedBinding reopens the approved binding of one reviewed original for independent authorization. It verifies the
// original against the durable occurrence and the reservation, then derives every fact of the binding from that verified
// selector, the reopened reservation, the owning attempt in history, the execution's grant and binding, and the current
// policy. The generation is the independently verified deployment generation; the reviewed tree comes from the builder.
//
// It mints no permission and adds no input, and it returns the binding only: the caller authorizes it with its own permission.
// An ordinary original, an incomplete authority, a missing owner, or any grant, argv or revision that differs from the
// reopened occurrence is refused before a binding exists.
func ReopenReviewedBinding(
	ctx context.Context,
	install FleetInstallation,
	origins FleetOrigins,
	ports ReviewedPorts,
	data []byte,
	history fleet.History,
	exec ft.Execution,
	access ft.Access,
	generation string,
	builder ft.Builder,
) (*ft.ReviewedBinding, error) {
	if !isReviewedOriginal(data) || generation == "" || strings.TrimSpace(generation) != generation || builder == nil {
		return nil, ErrReviewedAuthority
	}
	source, ok := builder.(reviewedSourceBuilder)
	if !ok {
		return nil, ErrReviewedAuthority
	}
	sel, owner, err := reopenSelector(ctx, install, origins, ports, data, history, exec)
	if err != nil {
		return nil, err
	}
	recipe, err := sel.reservation.Recipe(owner.AttemptID)
	if err != nil {
		return nil, err
	}
	reviewed, err := source.ReviewedSource(ctx, exec, access, sel.Identity.Reviewed)
	if err != nil {
		return nil, fmt.Errorf("derive reviewed source: %w", err)
	}
	if reviewed.Revision != sel.Identity.Reviewed {
		return nil, ErrReviewedSubstitution
	}
	tool := access.Policy.Tool
	binding := &ft.ReviewedBinding{
		Version:    ft.ReviewedVersion,
		Source:     reviewed,
		Candidate:  sel.Launch.Candidate,
		Proof:      sel.Identity.Generation,
		Deployment: generation,
		Reporter:   sel.Launch.Launch,
		Selection:  sel.Identity.Selection,
		Request: ft.ReviewedRequest{
			RequestID: sel.Identity.Request,
			AttemptID: owner.AttemptID,
			Message:   proto.CloneOf(history.Request),
			Recipe:    recipe,
		},
		Tool:    ft.ReviewedTool{Entry: tool.Entry, LockSHA256: tool.LockSHA256, ClosureSHA256: tool.ClosureSHA256},
		Outputs: slices.Clone(sel.reservation.Outputs),
	}
	return reviewedCheckedBinding(install, binding)
}

// reviewedCheckedBinding refuses a binding that has no commitment or that would disclose a host path, and otherwise returns it.
func reviewedCheckedBinding(install FleetInstallation, binding *ft.ReviewedBinding) (*ft.ReviewedBinding, error) {
	if _, err := binding.Commitment(); err != nil {
		return nil, fmt.Errorf("commit reviewed binding: %w", err)
	}
	if err := reviewedHostFree(install, binding); err != nil {
		return nil, err
	}
	return binding, nil
}

// reopenSelector verifies a reviewed original against the durable occurrence and returns its authorized selector with the
// owner of history. It requires an owner, the execution's grant to be the history's own records, and the execution's argv to
// be the released one.
func reopenSelector(
	ctx context.Context,
	install FleetInstallation,
	origins FleetOrigins,
	ports ReviewedPorts,
	data []byte,
	history fleet.History,
	exec ft.Execution,
) (*ReviewedSelector, fleet.AttemptFence, error) {
	work, err := reviewedAuthority(install, origins, ports)
	if err != nil {
		return nil, fleet.AttemptFence{}, err
	}
	prov, err := work.verifyReviewed(ctx, data, history)
	if err != nil {
		return nil, fleet.AttemptFence{}, err
	}
	sel := prov.reviewed
	if sel == nil || !sel.authorized() {
		return nil, fleet.AttemptFence{}, ErrReviewedAuthority
	}
	owner, err := reviewedOwner(history, exec, sel)
	if err != nil {
		return nil, fleet.AttemptFence{}, err
	}
	return sel, owner, nil
}

// reviewedOwner returns the active owner of history when the execution's grant and argv are the owner's own and the
// released ones. Anything else is refused before a binding exists.
func reviewedOwner(history fleet.History, exec ft.Execution, sel *ReviewedSelector) (fleet.AttemptFence, error) {
	owner, _ := store.FleetOwner(history)
	if owner.GrantID == "" || owner.AttemptID == "" {
		return fleet.AttemptFence{}, ErrReviewedAuthority
	}
	if err := reviewedGrantMatches(history, owner, exec.Grant); err != nil {
		return fleet.AttemptFence{}, err
	}
	if !slices.Equal(exec.Binding.Argv, sel.Launch.Argv) {
		return fleet.AttemptFence{}, ErrReviewedSubstitution
	}
	return owner, nil
}

// reviewedGrantMatches requires the execution's grant to be the history's own records: the request, the board, ruling, lease
// and attempt records, each byte-equal to the stored record of the same identity, with the lease and attempt being the owner
// the verified history names. A grant built from anything else is a substitution.
func reviewedGrantMatches(history fleet.History, owner fleet.AttemptFence, grant ft.Grant) error {
	records := []*fleetv1.FleetRecord{grant.Board, grant.Ruling, grant.Lease, grant.Attempt}
	if grant.Request == nil || slices.Contains(records, nil) {
		return ErrReviewedAuthority
	}
	if !proto.Equal(grant.Request, history.Request) || grant.Lease.GetRecordId() != owner.LeaseID ||
		grant.Attempt.GetRecordId() != owner.AttemptID {
		return ErrReviewedSubstitution
	}
	for _, record := range records {
		stored := reviewedRecord(history, record.GetRecordId())
		if stored == nil || !proto.Equal(stored, record) {
			return ErrReviewedSubstitution
		}
	}
	return nil
}

// reviewedRecord is the stored history record with id, or nil when the history holds none.
func reviewedRecord(history fleet.History, id string) *fleetv1.FleetRecord {
	for _, record := range history.Records {
		if record.GetRecordId() == id {
			return record
		}
	}
	return nil
}

// reviewedHostFree refuses a binding whose strings name the installation's private state directory, so no host path leaves
// through the output mapping, the tool entry or the reviewed tree. The recipe's host locations are checked where it is built.
func reviewedHostFree(install FleetInstallation, binding *ft.ReviewedBinding) error {
	if install.StateDir == "" {
		return nil
	}
	values := []string{binding.Tool.Entry, string(binding.Request.Recipe)}
	for _, out := range binding.Outputs {
		values = append(values, out.Path, out.Private)
	}
	for _, file := range binding.Source.Files {
		values = append(values, file.Path)
	}
	for _, value := range values {
		if strings.Contains(value, install.StateDir) {
			return fmt.Errorf("%w: binding would disclose a host path", ErrReviewedAuthority)
		}
	}
	return nil
}

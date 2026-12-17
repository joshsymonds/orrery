package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
)

// reviewedObserved is the part of a reviewed identity the candidate observes itself: the request, capture, arrival,
// selection and environment of the real occurrence and its resolved installation, and the launch the invocation approves.
// Work, generation, manifest and the reviewed source are proof-only facts. Only the producer's reservation can supply them.
func reviewedObserved(inv FleetInvocation, in FleetInputs, arrived time.Time) (ReviewedSelector, error) {
	environment, err := reviewedEnvironment(in)
	if err != nil {
		return ReviewedSelector{}, err
	}
	launch, err := reviewedLaunchIdentity(inv)
	if err != nil {
		return ReviewedSelector{}, err
	}
	return ReviewedSelector{
		Identity: ReviewedIdentity{
			Request:     inv.requestID(),
			Capture:     inv.ID,
			Arrival:     arrived.UTC().Format(time.RFC3339Nano),
			Selection:   reviewedSelection(inv, in),
			Environment: environment,
		},
		Launch: ReviewedLaunch{
			Candidate: in.Selection.CodeCommit,
			Argv:      append([]string(nil), inv.Argv...),
			Launch:    launch,
		},
	}, nil
}

// reviewedSelection digests the scope, the resolved selection, the overlays, the declaration, the proof run, the limit,
// the origin and the exact checkout inputs. Each list is preceded by its length, so the encoding is unambiguous.
func reviewedSelection(inv FleetInvocation, in FleetInputs) string {
	parts := make([]string, 0, 17+len(inv.Argv)+len(inv.Material.Files)+3*len(in.Selection.Edits))
	parts = append(parts,
		"selection", inv.Repository, in.Selection.CommonDir, in.Selection.CodeCommit, in.Selection.InstalledCommit,
		in.Selection.RequiredProfile, in.Selection.RequiredSource.String(), inv.Host, inv.Workspace, inv.ID,
		strconv.FormatInt(int64(inv.Limit), 10), in.Checkout.StepBase, in.Checkout.Comparison, in.Checkout.Material,
		strconv.Itoa(len(inv.Argv)),
	)
	parts = append(parts, inv.Argv...)
	parts = append(parts, strconv.Itoa(len(inv.Material.Files)))
	parts = append(parts, inv.Material.Files...)
	parts = append(parts, strconv.Itoa(len(in.Selection.Edits)))
	for _, edit := range in.Selection.Edits {
		parts = append(parts, edit.Path, edit.SHA256, strconv.FormatBool(edit.Deleted))
	}
	return signalIdentity(parts...)
}

// reviewedEnvironment digests the approved runner, capabilities and policy the origin supplies for the occurrence.
func reviewedEnvironment(in FleetInputs) (string, error) {
	parts := []string{"environment"}
	for _, component := range []*fleetv1.FleetComponent{in.Runner, in.Capabilities, in.Policy} {
		data, err := proto.MarshalOptions{Deterministic: true}.Marshal(component)
		if err != nil {
			return "", fmt.Errorf("encode approved environment: %w", err)
		}
		parts = append(parts, string(data))
	}
	return signalIdentity(parts...), nil
}

// matchReviewed compares what the reopened reservation claims with what the candidate observes. Each field is exact, and the
// launch keeps the candidate revision, the approved argv and the private launch identity distinct.
func matchReviewed(opened, observed ReviewedSelector) error {
	id, seen := opened.Identity, observed.Identity
	if id.Request != seen.Request || id.Capture != seen.Capture || id.Arrival != seen.Arrival ||
		id.Selection != seen.Selection || id.Environment != seen.Environment || !sameLaunch(opened.Launch, observed.Launch) {
		return ErrReviewedSubstitution
	}
	return nil
}

// authorizeReviewed opens the explicitly reviewed selector through the producer, then requires the occurrence the candidate
// observes to be the one the producer reopened. Nothing is taken from the selector itself.
func (w *workAuthority) authorizeReviewed(
	ctx context.Context,
	inv FleetInvocation,
	in FleetInputs,
	arrived time.Time,
) (*ReviewedSelector, error) {
	opened, err := w.reviewedPorts().Open(ctx, *inv.reviewed)
	if err != nil {
		return nil, err
	}
	observed, err := reviewedObserved(inv, in, arrived)
	if err != nil {
		return nil, err
	}
	err = matchReviewed(opened, observed)
	if err != nil {
		return nil, err
	}
	return &opened, nil
}

// reviewedCaptureWorktrees is the directory under the state directory where the capture service runs its captures. A capture
// row does not record its worktree, so the rebuilt occurrence derives it with the same rule as the capture service.
const reviewedCaptureWorktrees = "evidence-worktrees"

// reviewedWorkspace is the worktree a capture of repository at commit runs in, from the installation's state directory.
func reviewedWorkspace(stateDir, repository, commit string) string {
	return captureWorktreePath(filepath.Join(stateDir, reviewedCaptureWorktrees), repository, commit)
}

// reviewedInvocation rebuilds the occurrence a reviewed request names from its keys. A direct capture leads with one
// EVIDENCE_RUN key. An associated capture leads with its CAPTURE key and follows with one EVIDENCE_RUN key per brief. Every
// other input comes from the stored row and its epic, never from the broker or the selector.
func (w *workAuthority) reviewedInvocation(
	ctx context.Context,
	sel ReviewedSelector,
	keys []*fleetv1.FleetWorkKey,
) (FleetInvocation, error) {
	if len(keys) == 0 {
		return FleetInvocation{}, ErrReviewedSubstitution
	}
	if !reviewedBareLaunch(sel.Launch) {
		return w.reviewedLive(ctx, sel, keys)
	}
	switch keys[0].GetKind() {
	case fleetv1.FleetWorkKind_FLEET_WORK_KIND_EVIDENCE_RUN:
		if len(keys) != 1 {
			return FleetInvocation{}, ErrReviewedSubstitution
		}
		return w.reviewedDirect(ctx, sel, keys[0])
	case fleetv1.FleetWorkKind_FLEET_WORK_KIND_CAPTURE:
		return w.reviewedCapture(ctx, sel, keys)
	default:
		return FleetInvocation{}, ErrReviewedSubstitution
	}
}

// reviewedBriefKeys reports whether keys, after the capture's own key, are exactly one EVIDENCE_RUN key per brief the row
// names, in the row's order, each in the row's repository.
func reviewedBriefKeys(row store.Capture, keys []*fleetv1.FleetWorkKey) bool {
	if len(keys) != len(row.Briefs)+1 {
		return false
	}
	for i, brief := range row.Briefs {
		key := keys[i+1]
		isBrief := key.GetKind() == fleetv1.FleetWorkKind_FLEET_WORK_KIND_EVIDENCE_RUN
		if !isBrief || key.GetRepository() != row.Repository || key.GetWorkId() != brief {
			return false
		}
	}
	return true
}

// reviewedBareLaunch reports whether the selector's launch is the bare launch of its argv. Only a bare launch can be rebuilt from
// the stored row. A wrapped launch names a recipe the producer holds, and the row may not be stored before placement.
func reviewedBareLaunch(launch ReviewedLaunch) bool {
	return launch.Launch == bareLaunchIdentity(launch.Argv)
}

// reviewedLive rebuilds a wrapped reviewed occurrence from the producer's live reservation, not from the stored row. The reservation
// is the authority the producer reopened under the reserved check, so a physical occurrence is admitted before its capture row
// exists. The keys must name exactly the occurrence's CAPTURE key and one EVIDENCE_RUN key per brief, in order. Resolve then
// compares every observed field with the reopened reservation before any placement.
func (w *workAuthority) reviewedLive(
	ctx context.Context,
	sel ReviewedSelector,
	keys []*fleetv1.FleetWorkKey,
) (FleetInvocation, error) {
	opened, err := w.reviewedPorts().Open(ctx, sel)
	if err != nil {
		return FleetInvocation{}, err
	}
	if opened.reservation == nil || opened.reservation.occurrence == nil {
		return FleetInvocation{}, ErrReviewedAuthority
	}
	inv := *opened.reservation.occurrence
	head := keys[0]
	named := store.Capture{ID: inv.ID, Repository: inv.Repository, Briefs: inv.Briefs}
	if head.GetKind() != fleetv1.FleetWorkKind_FLEET_WORK_KIND_CAPTURE || head.GetWorkId() != inv.ID ||
		head.GetRepository() != inv.Repository || !reviewedBriefKeys(named, keys) {
		return FleetInvocation{}, ErrReviewedSubstitution
	}
	return inv, nil
}

// reviewedCapture rebuilds the associated capture the CAPTURE key names. The row must be the selector's capture, its briefs
// must be exactly the EVIDENCE_RUN keys that follow in order, and the candidate must be the row's commit. The rebuilt
// occurrence is then compared with the approved launch by Resolve, which refuses any difference.
func (w *workAuthority) reviewedCapture(
	ctx context.Context,
	sel ReviewedSelector,
	keys []*fleetv1.FleetWorkKey,
) (FleetInvocation, error) {
	if w.StateDir == "" {
		return FleetInvocation{}, ErrReviewedAuthority
	}
	head := keys[0]
	row, err := w.Store.Capture(ctx, head.GetWorkId())
	if errors.Is(err, store.ErrNoCapture) {
		return FleetInvocation{}, ErrReviewedSubstitution
	}
	if err != nil {
		return FleetInvocation{}, fmt.Errorf("read reviewed capture: %w", err)
	}
	if row.ID != sel.Identity.Capture || row.Step == "" || row.Repository != head.GetRepository() ||
		row.Commit != sel.Launch.Candidate || !reviewedBriefKeys(row, keys) {
		return FleetInvocation{}, ErrReviewedSubstitution
	}
	epic, err := w.Store.Epic(ctx, row.Epic)
	if err != nil || epic.Repository != row.Repository {
		return FleetInvocation{}, ErrReviewedSubstitution
	}
	name := epic.Host
	if row.Host != "" {
		name = row.Host
	}
	return FleetInvocation{
		Kind:       grants.KindCapture,
		ID:         row.ID,
		Epic:       row.Epic,
		Step:       row.Step,
		Runner:     row.Runner,
		Host:       w.host(name),
		Repository: row.Repository,
		Workspace:  reviewedWorkspace(w.StateDir, row.Repository, row.Commit),
		Revision:   row.Commit,
		Argv:       row.Argv,
		Launch:     row.Argv,
		Arrived:    row.Created,
		Limit:      time.Duration(row.Limit) * time.Second,
		Briefs:     row.Briefs,
		Material:   FleetMaterial{Files: row.Files},
	}, nil
}

// reviewedDirect rebuilds the direct capture the durable evidence run records for the reviewed key. The selector holds the
// identity and launch only, so every other input comes from the stored run and its epic, never from the broker.
func (w *workAuthority) reviewedDirect(
	ctx context.Context,
	sel ReviewedSelector,
	key *fleetv1.FleetWorkKey,
) (FleetInvocation, error) {
	if key.GetWorkId() != sel.Identity.Capture {
		return FleetInvocation{}, ErrReviewedSubstitution
	}
	run, err := w.Store.EvidenceRun(ctx, key.GetWorkId())
	if err != nil {
		return FleetInvocation{}, fmt.Errorf("read reviewed evidence run: %w", err)
	}
	epic, err := w.Store.Epic(ctx, run.Epic)
	if err != nil || epic.Repository != key.GetRepository() {
		return FleetInvocation{}, ErrReviewedSubstitution
	}
	name := epic.Host
	if run.Spec.AfterRelease {
		name = w.Controller
	}
	return FleetInvocation{
		Kind:       grants.KindCapture,
		ID:         run.ID,
		Epic:       run.Epic,
		Host:       w.host(name),
		Repository: key.GetRepository(),
		Workspace:  key.GetRepository(),
		Revision:   sel.Launch.Candidate,
		Argv:       run.Spec.Capture,
		Launch:     run.Spec.Capture,
		Limit:      time.Duration(run.Spec.Limit) * time.Second,
		Material:   FleetMaterial{Files: run.Spec.Artifacts},
	}, nil
}

// reviewedFence requires the active owner to be complete and to match its attempt record in the history. A missing or
// conflicting attempt is never adopted, and the feedback in the history never supplies placement.
func reviewedFence(history fleet.History, owner fleet.AttemptFence) error {
	if owner.GrantID == "" || owner.LeaseID == "" || owner.HolderID == "" || owner.AttemptID == "" ||
		owner.Machine.GetMachineId() == "" {
		return ErrReviewedAuthority
	}
	for _, record := range history.Records {
		if record.GetRecordId() != owner.AttemptID {
			continue
		}
		attempt := record.GetAttempt()
		if attempt == nil {
			return ErrReviewedAuthority
		}
		if attempt.GetLeaseId() != owner.LeaseID || attempt.GetGrantId() != owner.GrantID ||
			attempt.GetHolderId() != owner.HolderID || !proto.Equal(attempt.GetMachine(), owner.Machine) {
			return ErrReviewedSubstitution
		}
		return nil
	}
	return ErrReviewedAuthority
}

// verifyReviewed reopens a reviewed original against the durable occurrence. With an active owner it also compares the
// owner's grant, host and attempt with the producer's retained checkpoint before that placement is reused.
func (w *workAuthority) verifyReviewed(
	ctx context.Context,
	data []byte,
	history fleet.History,
) (FleetProvenance, error) {
	var sel ReviewedSelector
	if err := json.Unmarshal(data, &sel); err != nil || !sel.Identity.complete() || sel.Launch.Candidate == "" ||
		sel.Launch.Launch == "" {
		return FleetProvenance{}, ErrReviewedAuthority
	}
	req := history.Request
	if len(req.GetKeys()) == 0 || req.GetRequestId() != sel.Identity.Request {
		return FleetProvenance{}, ErrReviewedSubstitution
	}
	inv, err := w.reviewedInvocation(ctx, sel, req.GetKeys())
	if err != nil {
		return FleetProvenance{}, err
	}
	owner, _ := store.FleetOwner(history)
	active := owner.GrantID != ""
	if active {
		if fenceErr := reviewedFence(history, owner); fenceErr != nil {
			return FleetProvenance{}, fenceErr
		}
		// A granted placement has a checkpoint and its exchange directory. A reservation with neither is metadata only, so an
		// owner over it names a placement that was never checkpointed.
		if reviewedMetadataVerified(inv) {
			return FleetProvenance{}, ErrReviewedAuthority
		}
		inv.GrantID = owner.GrantID
	}
	inv.reviewed = &sel
	prov, err := w.Resolve(ctx, inv)
	if err != nil {
		return FleetProvenance{}, err
	}
	if active {
		placement := ReviewedPlacement{
			Generation: prov.reviewed.Identity.Generation,
			Grant:      owner.GrantID,
			Host:       owner.Machine.GetMachineId(),
			Attempt:    owner.AttemptID,
		}
		err = w.reviewedPorts().Resume(ctx, *prov.reviewed, placement)
		if err != nil {
			return FleetProvenance{}, err
		}
	}
	return prov, nil
}

// isReviewedOriginal reports whether data is a reviewed selector. An ordinary original has no identity member.
func isReviewedOriginal(data []byte) bool {
	var probe struct {
		Identity json.RawMessage `json:"identity"`
	}
	return json.Unmarshal(data, &probe) == nil && len(probe.Identity) > 0
}

// VerifyFleetOriginalReviewed is VerifyFleetOriginal with the composition's reviewed ports and origins. A reviewed original
// without complete ports is refused before any callback runs. An ordinary original is verified exactly as before.
func VerifyFleetOriginalReviewed(
	ctx context.Context,
	install FleetInstallation,
	origins FleetOrigins,
	ports ReviewedPorts,
	data []byte,
	history fleet.History,
) error {
	if !isReviewedOriginal(data) {
		return verifyFleetOriginal(ctx, install, data, history)
	}
	work, err := reviewedAuthority(install, origins, ports)
	if err != nil {
		return err
	}
	_, err = work.verifyReviewed(ctx, data, history)
	return err
}

// reviewedAuthority is the composition's work authority for reviewed occurrences. Complete ports, origins, a store and hosts
// are required, so a missing one refuses before any callback runs.
func reviewedAuthority(install FleetInstallation, origins FleetOrigins, ports ReviewedPorts) (*workAuthority, error) {
	if !ports.complete() || origins == nil || install.Store == nil || install.Hosts == nil {
		return nil, ErrReviewedAuthority
	}
	return &workAuthority{
		FleetInstallation: install,
		origins:           origins,
		reviewed:          func() ReviewedPorts { return ports },
	}, nil
}

package store

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/evidence"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/releasestep"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// loadDeliveryEvidence runs before a read is narrowed to one requirement. The
// snapshot and state always describe the entire graph, even on a keyed read.
func loadDeliveryEvidence(ctx context.Context, db sqlcgen.DBTX, record *v1.DeliveryRecord) error {
	if record.GetState() == ContractProposed || len(record.GetPlan().GetChanges()) == 0 {
		return nil
	}
	changes := make(map[string]*deliveryRevisions)
	for _, change := range record.GetPlan().GetChanges() {
		projection, err := obligationsOf(change.GetSpecification())
		if err != nil {
			return fmt.Errorf("read authorized proof for %s: %w", change.GetId(), err)
		}
		changes[change.GetId()] = &deliveryRevisions{DeliveryChange: change, projection: projection}
	}
	if err := readDeliveryRevisions(ctx, db, record, changes); err != nil {
		return err
	}
	if err := readDeliveryProofs(ctx, db, record, changes); err != nil {
		return err
	}
	shipped := true
	for _, change := range changes {
		if !FinalPhase(change.GetPhase()) {
			return nil
		}
		shipped = shipped && ShippedPhase(change.GetPhase())
	}
	if !shipped {
		if record.GetState() == deliveryRunning {
			record.State = deliveryNeedsWork
		}
		return nil
	}
	if err := bindDeliveryProof(ctx, db, record, changes); err != nil {
		return err
	}
	if err := bindBlueprintCombination(record, changes); err != nil {
		return err
	}
	if record.GetState() == deliveryRunning {
		record.State = PhaseVerifying
	}
	return readDeliveryJudgment(ctx, db, record, changes)
}

type deliveryRevisions struct {
	*v1.DeliveryChange
	projection proofObligations
	tag, pin   string
	after      []ReleaseRun
	commits    []string
}

func readDeliveryRevisions(
	ctx context.Context, db sqlcgen.DBTX, record *v1.DeliveryRecord, changes map[string]*deliveryRevisions,
) (err error) {
	rows, err := db.QueryContext(ctx, `SELECT e.id, e.phase, e.stored_base, e.release_tag,
        COALESCE((SELECT pin_json FROM proof_pins WHERE change_id=e.id), ''), d.authorized_version, d.authorized_plan
		FROM delivery_changes AS d JOIN epics AS e ON e.id = d.change_id
		WHERE d.contract = $1 AND d.revision = $2`, record.GetContract(), record.GetPlan().GetRevision())
	if err != nil {
		return fmt.Errorf("read delivery revisions: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var id, phase, integrated, tag, pin string
		var version, plan int64
		if err = rows.Scan(&id, &phase, &integrated, &tag, &pin, &version, &plan); err != nil {
			return fmt.Errorf("scan delivery revision: %w", err)
		}
		change := changes[id]
		if change == nil {
			return fmt.Errorf("plan %d has no member for execution %s", record.GetPlan().GetRevision(), id)
		}
		if change.AuthorizedVersion != version || change.AuthorizedPlan != plan {
			return fmt.Errorf("execution authorization changed for %s: %w", id, ErrContractVersion)
		}
		change.Phase, change.tag, change.pin = phase, tag, pin
		if phase == phaseDone {
			change.ReleasedRevision = integrated
		}
	}
	if err = rows.Err(); err != nil {
		return fmt.Errorf("list delivery revisions: %w", err)
	}
	queries := sqlcgen.New(db)
	for _, change := range changes {
		if !ShippedPhase(change.Phase) || change.Phase == phaseDone {
			continue
		}
		runs, readErr := readReleaseRuns(ctx, queries, change.Id)
		if readErr != nil {
			return readErr
		}
		change.release(runs)
	}
	return nil
}

// The final candidate can differ from both the release step's HEAD and the
// peeled tag. Expose the actual tag when available and keep evidence for the
// entire release, so the judge can compare it with checks on the candidate.
func (change *deliveryRevisions) release(runs []ReleaseRun) {
	for _, run := range runs {
		if run.Part == ReleasePartAfterRelease {
			change.after = append(change.after, run)
		}
	}
	since := LastReplan(runs)
	for _, run := range slices.Backward(runs) {
		if run.Part == ReleasePartCandidate && run.Attempt > since && run.Passed {
			change.ReleasedRevision = run.Head
			change.commits = append(change.commits, run.Head)
			since = run.Attempt - 1
			break
		}
	}
	var tagged string
	for _, run := range runs {
		if run.Attempt <= since || !run.Passed || run.Part != ReleasePartStep {
			continue
		}
		if run.Head != "" {
			change.ReleasedRevision = run.Head
			change.commits = append(change.commits, run.Head)
		}
		change.commits = append(change.commits, run.Commits...)
		if name, commit := releasestep.ReleasedTag(run.Evidence); name != "" && name == change.tag {
			tagged = commit
		}
	}
	if tagged != "" {
		change.ReleasedRevision = tagged
	}
}

// The original task links survive splits. Recheck the live claims and proof
// items (including the latest applied task version), never just the T label.
const deliveryProofQuery = `SELECT p.run, p.change_id, p.task, p.requirement, p.version, p.plan, p.target,
	r.revision, r.phase, r.verdict, r.judge_reason, r.spec, r.state, r.not_captured,
	CASE WHEN p.task = 0 THEN COALESCE(req.item, '') ELSE COALESCE(
		(SELECT v.evidence FROM epic_task_versions AS v WHERE v.epic = t.epic AND v.task = t.seq
		 AND v.state = 'applied' AND v.evidence IS NOT NULL ORDER BY v.version DESC LIMIT 1), t.evidence, '') END,
	COALESCE(t.additional_evidence, '[]'),
	CASE WHEN p.task = 0 THEN req.id IS NOT NULL ELSE t.seq IS NOT NULL AND t.status <> 'failed' AND
		(EXISTS (SELECT 1 FROM epic_task_requirements AS own WHERE own.epic = t.epic AND own.task = t.seq
			AND own.requirement = p.requirement) OR
		 EXISTS (SELECT 1 FROM epic_task_contributes AS other WHERE other.epic = t.epic AND other.task = t.seq
			AND other.requirement = p.requirement)) END
	FROM delivery_proofs AS p JOIN evidence_runs AS r ON r.id = p.run AND r.epic = p.change_id
	JOIN delivery_changes AS d ON d.contract = p.contract AND d.revision = $1 AND d.change_id = p.change_id
	LEFT JOIN epic_requirements AS req ON req.epic = p.change_id AND req.id = p.requirement
	LEFT JOIN epic_tasks AS t ON t.epic = p.change_id AND t.seq = p.task
	WHERE p.contract = $2 AND p.plan <= d.revision AND p.plan >= d.authorized_plan
	ORDER BY p.requirement, r.created, p.run`

type proofSource struct {
	state, missing, primary, additional string
	linked                              bool
}

func readDeliveryProofs(
	ctx context.Context, db sqlcgen.DBTX, record *v1.DeliveryRecord, changes map[string]*deliveryRevisions,
) (err error) {
	requirements := make(map[string]*v1.DeliveryRequirement)
	for _, requirement := range record.GetRequirements() {
		requirements[requirement.GetId()] = requirement
	}
	history, err := readProofHistory(ctx, db, record)
	if err != nil {
		return err
	}
	assigned, err := readAssignedProofs(ctx, db, slices.Collect(maps.Keys(changes))...)
	if err != nil {
		return err
	}
	rows, err := db.QueryContext(ctx, deliveryProofQuery, record.GetPlan().GetRevision(), record.GetContract())
	if err != nil {
		return fmt.Errorf("read delivery proof: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		proof := new(v1.DeliveryProof)
		var task int64
		var source proofSource
		err = rows.Scan(
			&proof.Run,
			&proof.Change,
			&task,
			&proof.Requirement,
			&proof.Version,
			&proof.Plan,
			&proof.Target,
			&proof.Revision,
			&proof.Phase,
			&proof.Verdict,
			&proof.Reason,
			&proof.Specification,
			&source.state,
			&source.missing,
			&source.primary,
			&source.additional,
			&source.linked,
		)
		if err != nil {
			return fmt.Errorf("scan delivery proof: %w", err)
		}
		requirement := requirements[proof.Requirement]
		if requirement == nil {
			continue
		}
		if task != 0 {
			proof.Task = fmt.Sprintf("T%d", task)
		}
		change := changes[proof.Change]
		proof.InapplicableReason, err = source.exclusion(proof, change, history)
		if err != nil {
			return fmt.Errorf("proof %s: %w", proof.Run, err)
		}
		if task == 1 {
			if err = assigned[proof.Change].attribute(proof); err != nil {
				return fmt.Errorf("subject of %s: %w", proof.Run, err)
			}
		}
		proof.Applicable = proof.InapplicableReason == ""
		requirement.Evidence = append(requirement.Evidence, proof)
	}
	if err = rows.Err(); err != nil {
		return fmt.Errorf("list delivery proofs: %w", err)
	}
	return nil
}

// attribute keeps a link the assignment filed for every Requirement visible under each. Another Requirement's accepted
// evidence is never this one's to cite, whatever it measured. Support stays applicable and says what it is.
func (a assignedProofs) attribute(proof *v1.DeliveryProof) error {
	note, sibling, err := a.note(proof.Specification, proof.Requirement)
	switch {
	case err != nil || note == "":
		return err
	case sibling:
		proof.InapplicableReason = note
	default:
		proof.Reason = strings.TrimSpace(proof.Reason + " [" + note + "]")
	}
	return nil
}

// Applicability describes what a run measured, not what the joined system does.
// A failed local check is still evidence for the judge to consider.
func (source proofSource) exclusion(
	proof *v1.DeliveryProof,
	change *deliveryRevisions,
	history proofHistory,
) (string, error) {
	if reason := history.exclusion(proof); reason != "" {
		return reason, nil
	}
	switch {
	case !source.linked || (!slices.Contains(change.GetOwns(), proof.Requirement) &&
		!slices.Contains(change.GetContributes(), proof.Requirement)):
		return "no longer linked to this requirement", nil
	case proof.Target != change.GetTarget():
		return "different delivery target", nil
	case source.missing != "":
		return source.missing, nil
	case source.state != runEnded || proof.Verdict == "":
		return "run has no verdict", nil
	case proof.Phase != evidence.PhaseGreen:
		return "baseline evidence", nil
	case change.GetReleasedRevision() == "":
		return "no delivered revision recorded", nil
	case !change.includesRevision(proof.Revision):
		return "revision outside the delivered candidate and release", nil
	}
	if proof.Specification != "" && proof.Specification == source.primary {
		return change.projectedEvidence(proof)
	}
	return source.itemExclusion(proof.Specification)
}

func (change *deliveryRevisions) includesRevision(revision string) bool {
	return revision != "" && (revision == change.GetReleasedRevision() || slices.Contains(change.commits, revision))
}

func (source proofSource) itemExclusion(spec string) (string, error) {
	additional, err := decodeList[evidence.Item](source.additional)
	if err != nil {
		return "", fmt.Errorf("decode additional proofs: %w", err)
	}
	item, err := decodeItem(spec)
	if err != nil {
		return "", fmt.Errorf("decode evidence item: %w", err)
	}
	for _, extra := range additional {
		if evidence.Current(item, extra) {
			return "", nil
		}
	}
	return "the current evidence item differs", nil
}

// A replay of an immutable Plan can be read in any order. Sorting keyed facts
// also keeps a narrowed read and a full read on the same compare-and-swap key.
func combinationKey(record *v1.DeliveryRecord, changes map[string]*deliveryRevisions) string {
	facts := make([]string, 0, 1+len(changes)+len(record.Requirements))
	facts = append(facts, fmt.Sprintf(
		"agreement %q %d %d %q %q %d %d",
		record.Contract,
		record.Version,
		record.Plan.Revision,
		record.Body,
		record.OwnerBody,
		record.OwnerVersion,
		record.AcceptedPlan,
	))
	for _, change := range changes {
		facts = append(
			facts,
			fmt.Sprintf(
				"change %q %q %q %q %q %q %q %q %d %d %q %q %q %q",
				change.Id,
				change.Repository,
				change.Base,
				change.Target,
				change.ReleasedRevision,
				change.Host,
				change.Owns,
				change.Contributes,
				change.AuthorizedVersion,
				change.AuthorizedPlan,
				change.Specification,
				change.tag,
				change.commits,
				change.pin,
			),
		)
	}
	for _, r := range record.Requirements {
		facts = append(facts, fmt.Sprintf("claim %q %q %q %q", r.Id, r.Claim, r.Owner, r.Contributors))
	}
	return deliveryDigest(facts)
}

func deliveryDigest(facts []string) string {
	slices.Sort(facts)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(facts, "\n"))))
}

// Reproduce the lookup key used before delivery proof pins. Never issue it for a new decision.
func legacyDeliverySnapshot(record *v1.DeliveryRecord, changes map[string]*deliveryRevisions) string {
	facts := make([]string, 0, len(changes))
	for _, change := range changes {
		facts = append(facts, fmt.Sprintf("change %q %q %q %q %q %q", change.GetId(), change.GetRepository(),
			change.GetTarget(), change.GetReleasedRevision(), change.tag, change.commits))
	}
	for _, requirement := range record.GetRequirements() {
		for _, proof := range requirement.GetEvidence() {
			if proof.GetApplicable() {
				facts = append(
					facts,
					fmt.Sprintf("proof %q %q %q", requirement.GetId(), proof.GetRun(), proof.GetVerdict()),
				)
			}
		}
	}
	slices.Sort(facts)
	text := fmt.Sprintf(
		"%q %d %d\n%s",
		record.GetContract(),
		record.GetVersion(),
		record.GetPlan().GetRevision(),
		strings.Join(facts, "\n"),
	)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(text)))
}

// Without proof pins the snapshot has only the evidence digest. Blueprint
// observations need the same stable combination key as pinned deliveries.
func bindBlueprintCombination(record *v1.DeliveryRecord, changes map[string]*deliveryRevisions) error {
	if strings.Contains(record.Snapshot, ".") {
		return nil
	}
	body, err := decodeEpicContract(record.Body)
	if err != nil {
		return err
	}
	if len(body.GetBlueprints()) != 0 {
		record.Snapshot = combinationKey(record, changes) + "." + record.Snapshot
	}
	return nil
}

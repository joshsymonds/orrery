package store

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/lib/pq"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// Subjects names the accepted Requirement each evidence position of
// task proves. A single link is the subject of every position. Acceptance
// issues several Requirements in order, each with its own item, before the
// supporting evidence, which proves none of them alone and has the subject "".
// It reports false when a link or its item no longer matches the agreement,
// because a receipt could then answer for another claim.
func (task ChangeTask) Subjects(requirements []ChangeRequirement) ([]string, bool) {
	items := slices.Concat([]evidence.Item{task.Evidence}, task.AdditionalEvidence)
	subjects := make([]string, len(items))
	links := slices.Concat(task.Requirements, task.Contributes)
	if len(links) == 1 {
		for pos := range subjects {
			subjects[pos] = links[0]
		}
		return subjects, true
	}
	if len(links) == 0 || len(task.Contributes) != 0 || len(links) > len(subjects) {
		return nil, false
	}
	for pos, id := range links {
		at := slices.IndexFunc(requirements, func(r ChangeRequirement) bool { return r.ID == id })
		if at < 0 || slices.Contains(links[:pos], id) || !evidence.Current(requirements[at].Item, items[pos]) {
			return nil, false
		}
		subjects[pos] = id
	}
	return subjects, true
}

// supportsAssignment labels evidence accepted for the assignment and for no single Requirement.
const supportsAssignment = "supports the assignment"

// assignedProofs holds the items of one direct assignment and the subject of each. It is empty when the map is
// ambiguous, which leaves every recorded link as it was filed.
type assignedProofs struct {
	items    []evidence.Item
	subjects []string
}

// subject returns the Requirement spec was accepted for, "" for support. It reports false when spec is no item of the
// assignment or was accepted for several subjects.
func (a assignedProofs) subject(spec string) (string, bool, error) {
	if len(a.subjects) == 0 {
		return "", false, nil
	}
	measured, err := decodeItem(spec)
	if err != nil {
		return "", false, err
	}
	subject, found := "", false
	for pos, item := range a.items {
		if !evidence.Current(item, measured) {
			continue
		}
		if found && a.subjects[pos] != subject {
			return "", false, nil
		}
		subject, found = a.subjects[pos], true
	}
	return subject, found, nil
}

// note says how evidence of spec relates to requirement, which a task links it to: whose accepted evidence it is when
// that is another Requirement, or that it is support. It is empty for the Requirement's own and for an unknown subject.
func (a assignedProofs) note(spec, requirement string) (text string, sibling bool, err error) {
	subject, known, err := a.subject(spec)
	switch {
	case err != nil || !known || subject == requirement:
		return "", false, err
	case subject == "":
		return supportsAssignment, false, nil
	}
	return "accepted evidence for " + subject, true, nil
}

// The items are the live ones, including the latest applied task version, as in deliveryProofQuery.
const assignedProofsSQL = `SELECT t.epic,l.requirement,l.contributes,r.item,COALESCE(
 (SELECT v.evidence FROM epic_task_versions v WHERE v.epic=t.epic AND v.task=t.seq
 AND v.state='applied' AND v.evidence IS NOT NULL ORDER BY v.version DESC LIMIT 1),t.evidence,''),
 COALESCE(t.additional_evidence,'[]')
 FROM epic_tasks t JOIN (
 SELECT epic,task,position,requirement,false AS contributes FROM epic_task_requirements WHERE epic=ANY($1::text[])
 UNION ALL SELECT epic,task,position,requirement,true FROM epic_task_contributes WHERE epic=ANY($1::text[])
 ) l ON l.epic=t.epic AND l.task=t.seq
 JOIN epic_requirements r ON r.epic=t.epic AND r.id=l.requirement
 WHERE t.epic=ANY($1::text[]) AND t.seq=1 AND t.turn=0 ORDER BY t.epic,l.contributes,l.position`

// readAssignedProofs maps each of changes that acceptance assigned directly to its proofs. Other Changes are absent.
func readAssignedProofs(
	ctx context.Context, db sqlcgen.DBTX, changes ...string,
) (_ map[string]assignedProofs, err error) {
	rows, err := db.QueryContext(ctx, assignedProofsSQL, pq.Array(changes))
	if err != nil {
		return nil, fmt.Errorf("read assigned proofs: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	assigned := make(map[string]*ChangeRow)
	for rows.Next() {
		var change, id, accepted, primary, additional string
		var contributes bool
		if err = rows.Scan(&change, &id, &contributes, &accepted, &primary, &additional); err != nil {
			return nil, fmt.Errorf("scan assigned proof: %w", err)
		}
		row := assigned[change]
		if row == nil {
			var task ChangeTask
			if task.Evidence, err = decodeItem(primary); err != nil {
				return nil, fmt.Errorf("assignment of %s: %w", change, err)
			}
			if task.AdditionalEvidence, err = decodeList[evidence.Item](additional); err != nil {
				return nil, fmt.Errorf("additional evidence of %s: %w", change, err)
			}
			row = &ChangeRow{Tasks: []ChangeTask{task}}
			assigned[change] = row
		}
		item, decodeErr := decodeItem(accepted)
		if decodeErr != nil {
			return nil, fmt.Errorf("requirement %s of %s: %w", id, change, decodeErr)
		}
		row.Requirements = append(row.Requirements, ChangeRequirement{ID: id, Item: item})
		if contributes {
			row.Tasks[0].Contributes = append(row.Tasks[0].Contributes, id)
		} else {
			row.Tasks[0].Requirements = append(row.Tasks[0].Requirements, id)
		}
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("list assigned proofs: %w", err)
	}
	return assignmentIndex(assigned), nil
}

func assignmentIndex(assigned map[string]*ChangeRow) map[string]assignedProofs {
	proofs := make(map[string]assignedProofs, len(assigned))
	for change, row := range assigned {
		task := row.Tasks[0]
		if subjects, known := task.Subjects(row.Requirements); known {
			proofs[change] = assignedProofs{
				items: slices.Concat([]evidence.Item{task.Evidence}, task.AdditionalEvidence), subjects: subjects,
			}
		}
	}
	return proofs
}

package enginehost

import (
	"fmt"
	"slices"
	"strings"
)

// priorFindingsField names the reviewer's entry for each finding of the brief's prior reviews.
const priorFindingsField = "priorFindings"

const priorFindingRow = "prior finding"

// releasePriorInstruction is given only to a review whose Change has unresolved findings from an earlier one.
const releasePriorInstruction = "The priorReviews field holds what earlier independent reviews of this Change left " +
	"unresolved, each on the revision it judged. After deriving your own challenges, check every finding against this " +
	"candidate and the effective agreement, along with the interactions its correction affects. Return exactly one " +
	"priorFindings entry per finding, with the index the finding carries. Set resolved to true only when this " +
	"candidate corrects the finding, or the effective agreement or evidence shows that it does not apply. Otherwise set " +
	"it to false. Another review's silence resolves nothing. In reason cite the code, record or output that shows it " +
	"either way, and put every open question in uncertainties. A finding that is unresolved or uncertain blocks every " +
	"claim of this release, and later reviews receive the original again, so do not repeat it as a challenge or in a " +
	"claim. Judge each claim on its own evidence, and return a new defect as a challenge."

// releasePriorAnswer is the review's disposition of one earlier finding.
type releasePriorAnswer struct {
	releaseRow
	Resolved bool `json:"resolved"`
}

// priorFinding is an earlier finding with the review that made it.
type priorFinding struct {
	ReleaseFinding
	step, revision string
}

func (f priorFinding) label() string {
	about := strings.Join(slices.DeleteFunc([]string{f.Duty, f.Challenge}, blank), ", ")
	if about != "" {
		about = " (" + about + ")"
	}
	return fmt.Sprintf(
		"Prior finding %d from review step %s on %s%s: %q",
		f.Index,
		f.step,
		f.revision,
		about,
		f.Finding,
	)
}

// indexFindings numbers every earlier finding from 1 in the order the brief gives them, and returns them in that
// order. The caller's reviews are left as they were.
func (brief *ReleaseBrief) indexFindings() []priorFinding {
	var all []priorFinding
	brief.PriorReviews = slices.Clone(brief.PriorReviews)
	for i := range brief.PriorReviews {
		review := &brief.PriorReviews[i]
		review.Findings = slices.Clone(review.Findings)
		for j := range review.Findings {
			review.Findings[j].Index = len(all) + 1
			all = append(all, priorFinding{review.Findings[j], review.Step, review.Revision})
		}
	}
	return all
}

// priorResults reports each disposition once with its original finding, and returns those that leave one open. The
// answers have passed rowDefects. PriorReleaseReview omits them, since the original stays with the review that made it.
func (a releaseAnswer) priorResults(prior []priorFinding) (summary string, doubts []string) {
	var b strings.Builder
	for _, got := range a.PriorFindings {
		text := prior[got.Index-1].label()
		switch {
		case !got.Resolved:
			text += " is not resolved: "
		case len(got.Uncertainties) > 0:
			text += " is uncertain: "
		default:
			text += " is resolved: "
		}
		text += strings.Join(slices.Concat([]string{got.Reason}, got.Uncertainties), "; ")
		if !got.Resolved || len(got.Uncertainties) > 0 {
			doubts = append(doubts, text)
		}
		b.WriteString(" " + text + ".")
	}
	return b.String(), doubts
}

// releaseRow is what the reviewer returns for every indexed item it is asked about.
type releaseRow struct {
	Index         int      `json:"index"`
	Reason        string   `json:"reason"`
	Uncertainties []string `json:"uncertainties"`
}

func (r releaseRow) row() releaseRow { return r }

// rowDefects names every structural gap in the review's rows for n items of a kind: an item with no row, a row for no
// item or a repeated one, and a row without a reason or its list of uncertainties.
func rowDefects[R interface{ row() releaseRow }](kind string, n int, rows []R) []string {
	var defects []string
	seen := make([]bool, n)
	for _, r := range rows {
		got := r.row()
		switch {
		case got.Index < 1 || got.Index > n:
			defects = append(defects, fmt.Sprintf("%s %d is unknown", kind, got.Index))
			continue
		case seen[got.Index-1]:
			defects = append(defects, fmt.Sprintf("%s %d is repeated", kind, got.Index))
		case blank(got.Reason) || got.Uncertainties == nil || slices.ContainsFunc(got.Uncertainties, blank):
			defects = append(defects, fmt.Sprintf("%s %d is unexplained or lacks its uncertainties", kind, got.Index))
		}
		seen[got.Index-1] = true
	}
	for i, answered := range seen {
		if !answered {
			defects = append(defects, fmt.Sprintf("%s %d is unanswered", kind, i+1))
		}
	}
	return defects
}

// rowsSchema is the array of releaseRow objects that also carry the fields in extra.
func rowsSchema(extra map[string]any) map[string]any {
	const itemsKey = "items"
	text := map[string]string{nodeType: schemaString}
	fields := map[string]any{
		indexField:         map[string]string{nodeType: schemaInteger},
		reasonKey:          text,
		uncertaintiesField: map[string]any{nodeType: schemaArray, itemsKey: text},
	}
	for name, field := range extra {
		fields[name] = field
	}
	return map[string]any{nodeType: schemaArray, itemsKey: schemaObjectFields(fields)}
}

package delivery

import (
	"slices"
	"strings"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// A slash is outside validID, so an assignment question can never collide
// with a Finding or become an Engineer's correction target.
const coveragePrefix = "coverage/"

func coverageQuestion(id string) bool { return strings.HasPrefix(id, coveragePrefix) }

// An ended Discovery attempt with no usable return leaves a coverage
// question. An explicit stop always remains a stop.
func missingReport(i *v1.Invocation) bool {
	return i.GetReviewTask().GetStage() == discovery && i.State == ended && !i.Stopped && !completeTask(i)
}

func (s *state) coverageQuestions(r *v1.Review) []string {
	var questions []string
	for _, id := range r.Assignments {
		i := s.invocation(id)
		if i.ReviewTask.Stage == discovery && (i.Status == blocked || missingReport(i)) {
			questions = append(questions, coveragePrefix+id)
		}
	}
	return questions
}

// On an explicit grant after Materiality, spend the remaining pass only
// on assignments whose gaps mattered. Keep every reported claim available
// for consolidation alongside any new evidence.
func (s *state) resumeCoverage(last *v1.Review, risk string, now time.Time) bool {
	if last.Stage != materiality || len(last.Assignments) == 0 {
		return false
	}
	judge := s.invocation(last.Assignments[len(last.Assignments)-1])
	if !completeTask(judge) {
		return false
	}
	missing := make(map[string]bool)
	for _, v := range judge.ReviewTask.Verdicts {
		if v.Result == claimGap && coverageQuestion(v.Finding) {
			missing[strings.TrimPrefix(v.Finding, coveragePrefix)] = true
		}
	}
	if len(missing) == 0 {
		return false
	}
	next := s.successor(last, now)
	next.Stage, next.Risk, next.Plan = discovery, risk, last.Plan
	next.Discovered = slices.Clone(s.candidate(last.Candidate).Submission.Changes)
	next.ReopenedGroups = slices.Clone(last.ReopenedGroups)
	next.Findings = slices.Clone(last.Findings)
	for _, id := range last.Assignments {
		t := s.invocation(id).ReviewTask
		if missing[id] && !missingReport(s.invocation(id)) {
			s.task(next, t.Scope, t.Groups, nil).Focus = t.Focus
		} else if t.Stage != materiality {
			next.Assignments = append(next.Assignments, id)
		}
	}
	return true
}

func noDiscoveryEvidence(r *v1.Review, tasks []*v1.Invocation) bool {
	return len(r.Findings) == 0 && !slices.ContainsFunc(tasks, completeTask)
}

func reportedOrMissing(i *v1.Invocation) bool { return completeTask(i) || missingReport(i) }

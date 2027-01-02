package delivery

import (
	"slices"
	"strings"
	"testing"
	"time"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

func candidateLedger(ids ...string) (*state, *v1.Review) {
	s := sampleState()
	ch := &v1.Change{Generation: 1, Commission: &v1.Commission{Id: "render", Owned: []string{"src/"}}}
	s.Changes = []*v1.Change{ch}
	s.assign(ch, "work")
	s.invocation(ch.Engineer).State = ended
	ch.Candidate, ch.Phase = "frozen", reviewing
	k := &v1.Candidate{
		Generation: 1, Assembler: "render", Revision: "head",
		Submission: &v1.Submission{Id: "frozen", Changes: []string{"render"}},
	}
	s.Candidates = []*v1.Candidate{k}
	s.beginReview(k, ch.Engineer, "", time.Now())
	r := s.lastReview(k)
	r.Findings = ids
	for _, id := range ids {
		s.Findings = append(s.Findings, &v1.Finding{Id: id, Claim: &v1.Claim{Failure: "failure " + id}})
	}
	s.reconcileClaims(r)
	return s, r
}

func sealCandidateTask(i *v1.Invocation) {
	i.State, i.Status, i.Summary, i.ReviewTask.Sealed = ended, done, "complete", 1
}

func candidateVerdict(id, result, expected string) *v1.Verdict {
	return &v1.Verdict{Finding: id, Result: result, Evidence: "proof " + id, Expected: expected,
		Rating: &v1.ReviewRating{Impact: 2, Frequency: 1, Reach: 2, Persistence: 3}}
}

func TestCandidateScopeExpected(t *testing.T) {
	s, r := candidateLedger("fix", "copy")
	for _, stage := range []string{materiality, assessment} {
		r.Stage = stage
		task := s.task(r, "judge", nil, r.Findings)
		if !task.RequireExpected || !strings.Contains(stageInstructions(task), `"expected"`) {
			t.Errorf("%s missing the observable obligation contract", stage)
		}
		for _, expected := range []string{"", "  ", strings.Repeat("a", maxClaimBytes+1)} {
			if s.verdict(task, candidateVerdict("fix", correctClaim, expected)) == nil {
				t.Fatalf("%s accepted %d bytes of invalid expected behavior", stage, len(expected))
			}
		}
		if s.verdict(task, candidateVerdict("fix", dismissClaim, "discard")) == nil {
			t.Fatal("dismissal created an obligation")
		}
		if err := s.verdict(task, candidateVerdict("fix", correctClaim, "preserve null")); err != nil {
			t.Fatal(err)
		}
		if stage == materiality {
			dup := candidateVerdict("copy", correctClaim, "")
			dup.SameAs = "fix"
			if err := s.verdict(task, dup); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestCandidateScopeLegacyHandoff(t *testing.T) {
	s, r := candidateLedger("fix")
	i := s.invocation(r.Assignments[0])
	i.ReviewTask.RequireExpected = false
	if err := s.verdict(i.ReviewTask, candidateVerdict("fix", correctClaim, "")); err != nil {
		t.Fatal(err)
	}
	sealCandidateTask(i)
	s.advance(r, time.Now())
	if len(r.Assignments) != 1 || r.Conclusion != v1.Conclusion_CONCLUSION_CHANGES_REQUESTED {
		t.Fatal("lost historical handoff", r)
	}
}

func TestCandidateScopeCombinedLedger(t *testing.T) {
	s, r := candidateLedger("fix", "copy", "trivial", "trace")
	m := s.invocation(r.Assignments[0])
	dup := candidateVerdict("copy", correctClaim, "")
	dup.SameAs = "fix"
	fix := candidateVerdict("fix", correctClaim, "preserve null")
	fix.Owned = []string{"src/null"}
	for _, v := range []*v1.Verdict{fix, dup, candidateVerdict("trivial", dismissClaim, ""), candidateVerdict("trace", investigateClaim, "")} {
		if err := s.verdict(m.ReviewTask, v); err != nil {
			t.Fatal(err)
		}
	}
	sealCandidateTask(m)
	s.advance(r, time.Now())
	trace := s.invocation(r.Assignments[1])
	trace.ReviewTask.Verdicts = []*v1.Verdict{{Finding: "trace", Result: confirmedClaim, Evidence: "reachable"}}
	sealCandidateTask(trace)
	s.advance(r, time.Now())
	judge := s.invocation(r.Assignments[2])
	if judge.ReviewTask.Stage != assessment || len(s.Assignments) != 0 {
		t.Fatal(r)
	}
	if err := s.verdict(judge.ReviewTask, candidateVerdict("trace", correctClaim, "accept zero")); err != nil {
		t.Fatal(err)
	}
	sealCandidateTask(judge)
	s.advance(r, time.Now())
	if r.Stage != scopeStage || len(r.Assignments) != 5 || r.Sealed != 0 || len(s.Assignments)+len(s.Notices) != 0 {
		t.Fatal("expected one pair before any dispatch", r)
	}
	for n, scope := range []string{scopeRigidity, scopeConformance} {
		i := s.invocation(r.Assignments[3+n])
		if i.ReviewTask.Scope != scope || !slices.Equal(i.ReviewTask.Claims, []string{"fix", "trace"}) {
			t.Fatal(i.ReviewTask)
		}
		i.ReviewTask.Expectations = "handle valid input"
		i.ReviewTask.ScopeReport = &v1.ScopeReport{}
		sealCandidateTask(i)
		if n == 0 && s.advance(r, time.Now()) {
			t.Fatal("one report advanced the Review")
		}
	}
	s.advance(r, time.Now())
	if r.Conclusion != v1.Conclusion_CONCLUSION_CHANGES_REQUESTED || len(s.Notices) != 1 ||
		len(s.Assignments) != 1 || !strings.Contains(s.Assignments[0].Brief.Brief, fix.Expected) ||
		!slices.Equal(r.Blockers, []string{"fix", "trace"}) {
		t.Fatal("lost batched corrections", r, s.Assignments)
	}
}

func disputedCandidate(t *testing.T, ids ...string) (*state, *v1.Review) {
	t.Helper()
	s, r := candidateLedger(ids...)
	m := s.invocation(r.Assignments[0])
	for _, id := range ids {
		v := candidateVerdict(id, correctClaim, "allow "+id)
		v.Change, v.Owned = "render", []string{"src/" + id}
		if err := s.verdict(m.ReviewTask, v); err != nil {
			t.Fatal(err)
		}
	}
	sealCandidateTask(m)
	s.advance(r, time.Now())
	if r.Stage != scopeStage || len(r.Assignments) != 3 {
		t.Fatal("missing scope pair", r)
	}
	for _, id := range r.Assignments[1:] {
		i := s.invocation(id)
		i.ReviewTask.Expectations = "handle unattended work"
		i.ReviewTask.ScopeReport = &v1.ScopeReport{}
		sealCandidateTask(i)
	}
	s.invocation(r.Assignments[1]).ReviewTask.ScopeReport.Concerns = []*v1.ScopeConcern{{
		Subjects: []string{"1"}, Basis: "unattended work", Counterexample: "operator missing",
	}}
	return s, r
}

func TestCandidateScopeArbitration(t *testing.T) {
	s, r := disputedCandidate(t, "first", "second", "third", "fourth")
	s.invocation(r.Assignments[2]).ReviewTask.ScopeReport.Concerns = []*v1.ScopeConcern{{
		Subjects: []string{"4", "1"}, Basis: "cumulative restriction", Counterexample: "no destination left",
	}}
	s.advance(r, time.Now())
	if r.Stage != arbitrationStage || len(r.Assignments) != 4 || r.Sealed != 0 ||
		len(s.Notices)+len(s.Assignments) != 0 {
		t.Fatal("missing independent arbitration", r)
	}
	judge := s.invocation(r.Assignments[3])
	task := judge.ReviewTask
	if !slices.Equal(task.Claims, []string{"first", "fourth"}) || task.RequireExpected || projectRole(judge) {
		t.Fatal(task)
	}
	prompt, err := s.candidatePrompt(t.Context(), judge)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"allow first", "allow fourth", "failure fourth", "proof first", "operator missing", "cumulative restriction", "no destination left", "dismiss", "gap"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("arbitration missing %q in %s", want, prompt)
		}
	}
	if strings.Contains(prompt, "allow second") || strings.Contains(prompt, "changes_requested") {
		t.Fatal("arbitration expanded to unrelated work", prompt)
	}
	for _, invalid := range []*v1.Verdict{
		candidateVerdict("first", correctClaim, ""),
		{Finding: "second", Result: dismissClaim, Evidence: "unassigned"},
		{Finding: "first", Result: observeClaim, Evidence: "reopen"},
		{Finding: "first", Result: correctClaim, Evidence: "reroute", Change: "render"},
		{Finding: "first", Result: correctClaim, Evidence: "replace", Expected: "something else"},
	} {
		if s.verdict(task, invalid) == nil {
			t.Fatal("invalid arbitration", invalid)
		}
	}
	if err := s.verdict(
		task,
		&v1.Verdict{Finding: "fourth", Result: dismissClaim, Evidence: "unrequested"},
	); err != nil {
		t.Fatal(err)
	}
	if err := s.verdict(task, &v1.Verdict{Finding: "first", Result: correctClaim, Evidence: "necessary"}); err != nil {
		t.Fatal(err)
	}
	sealCandidateTask(judge)
	s.advance(r, time.Now())
	if !slices.Equal(r.Blockers, []string{"first", "second", "third"}) ||
		r.Conclusion != v1.Conclusion_CONCLUSION_CHANGES_REQUESTED || len(s.Assignments) != 3 || len(s.Notices) != 1 ||
		s.finding("fourth").CorrectionActor != "" {
		t.Fatal("incorrect dispatch", r, s.Assignments)
	}
	source := s.invocation(r.Execution)
	if len(source.ReviewTask.Routes) != 3 || s.finding("first").CorrectionActor != source.Id ||
		!strings.Contains(s.Assignments[0].Brief.Brief, "proof first") {
		t.Fatal("lost original evidence or route", source, s.Assignments)
	}
}

func TestCandidateScopeResolution(t *testing.T) {
	for _, test := range []string{"accept", "retest", "gap"} {
		t.Run(test, func(t *testing.T) {
			s, r := disputedCandidate(t, "fix")
			if test == "retest" {
				r.Blockers = append([]string{"prior"}, r.Blockers...)
				s.Findings = append(s.Findings, &v1.Finding{Id: "prior", CorrectionActor: "earlier"})
				r.Carried = map[string]string{"fixed": "old closure"}
			}
			s.advance(r, time.Now())
			if r.Stage != arbitrationStage {
				t.Fatal(r)
			}
			i := s.invocation(r.Assignments[3])
			v := &v1.Verdict{Finding: "fix", Result: dismissClaim, Evidence: "outside agreement"}
			if test == "gap" {
				v.Result, v.Evidence = claimGap, "who approves a destination?"
			}
			if err := s.verdict(i.ReviewTask, v); err != nil {
				t.Fatal(err)
			}
			sealCandidateTask(i)
			s.advance(r, time.Now())
			if len(s.Assignments) != 0 || s.finding("fix").CorrectionActor != "" {
				t.Fatal("unexpected repair")
			}
			switch test {
			case "accept":
				if !s.reviewAccepted(s.candidate(r.Candidate)) || len(r.Blockers) != 0 {
					t.Fatal(r)
				}
			case "retest":
				if r.Stage != closure ||
					!slices.Equal(s.invocation(r.Execution).ReviewTask.Claims, []string{"prior"}) ||
					r.Carried["fixed"] != "old closure" {
					t.Fatal("lost earlier Closure", r)
				}
			case "gap":
				if r.Conclusion != v1.Conclusion_CONCLUSION_INCONCLUSIVE || !strings.Contains(r.Gap, v.Evidence) ||
					s.change("render").Phase != blocked {
					t.Fatal("Director needs the unresolved question", r)
				}
			}
		})
	}
}

func TestCandidateScopeGapRediscovery(t *testing.T) {
	s, r := disputedCandidate(t, "optional", "unclear", "undisputed")
	k := s.candidate(r.Candidate)
	k.Submission.Changes = append(k.Submission.Changes, "input")
	k.Constituents = map[string]string{"input": "retained"}
	s.change("render").Commission.Integrates = []string{"input"}
	input := &v1.Change{Generation: 1, Commission: &v1.Commission{Id: "input"}, Phase: reviewing,
		Candidate: r.Candidate, Revision: "retained"}
	s.Changes = append(s.Changes, input)
	s.Findings = append(s.Findings, &v1.Finding{Id: "prior", CorrectionActor: "earlier", CorrectionChange: "input"})
	r.Blockers = append([]string{"prior"}, r.Blockers...)
	r.Carried = map[string]string{"fixed": "old closure"}
	s.invocation(r.Assignments[1]).ReviewTask.ScopeReport.Concerns[0].Subjects = []string{"1", "2"}
	s.advance(r, time.Now())
	judge := s.invocation(r.Assignments[3])
	for _, v := range []*v1.Verdict{
		{Finding: "optional", Result: dismissClaim, Evidence: "outside agreement"},
		{Finding: "unclear", Result: claimGap, Evidence: "who approves a destination?"},
	} {
		if err := s.verdict(judge.ReviewTask, v); err != nil {
			t.Fatal(err)
		}
	}
	sealCandidateTask(judge)
	s.advance(r, time.Now())
	if len(s.Assignments) != 0 || !strings.Contains(r.Gap, "who approves") {
		t.Fatal("expected an unresolved question without dispatch", r)
	}
	grant := &v1.DiscoveryGrant{Candidate: r.Candidate, Risk: "approval"}
	if err := s.authorizeDiscovery(grant, time.Now()); err != nil {
		t.Fatal(err)
	}
	next := s.lastReview(s.candidate(r.Candidate))
	if next.Stage != planning || !slices.Equal(next.Blockers, []string{"prior"}) ||
		next.Carried["fixed"] != "old closure" {
		t.Error("fresh Discovery should inherit only earlier Closure", next)
	}
	s.Findings = append(s.Findings, &v1.Finding{Id: "new", Claim: &v1.Claim{Failure: "lost input"}})
	next.Findings = []string{"new"}
	s.reconcileClaims(next)
	m := s.invocation(next.Assignments[0])
	if err := s.verdict(m.ReviewTask, candidateVerdict("new", correctClaim, "retain input")); err != nil {
		t.Fatal(err)
	}
	sealCandidateTask(m)
	s.advance(next, time.Now())
	for _, id := range next.Assignments[1:] {
		i := s.invocation(id)
		i.ReviewTask.Expectations = "retain input"
		i.ReviewTask.ScopeReport = &v1.ScopeReport{}
		sealCandidateTask(i)
	}
	s.advance(next, time.Now())
	if next.Conclusion != v1.Conclusion_CONCLUSION_CHANGES_REQUESTED || s.finding("new").CorrectionChange != "render" {
		t.Fatal("missing new correction", next)
	}
	if !s.pendingCorrections("render", []string{"render"}) {
		t.Fatal("allowed omission of the earlier corrected contribution")
	}
	if s.pendingCorrections("render", k.Submission.Changes) {
		t.Fatal("waiting for a second return of an unchanged corrected input", next.Blockers)
	}
	input.Revision = "different"
	if !s.pendingCorrections("render", k.Submission.Changes) {
		t.Fatal("trusted a changed input before its return")
	}
	input.Revision, input.Candidate = "retained", ""
	if !s.pendingCorrections("render", k.Submission.Changes) {
		t.Fatal("trusted a withdrawn input")
	}
	if judge.ReviewTask.Verdicts[0].Evidence != "outside agreement" || s.finding("optional").CorrectionChange != "" {
		t.Fatal("lost dismissal evidence or routed a dismissed correction", judge)
	}
}

func TestCandidateScopeRecovery(t *testing.T) {
	for _, stage := range []string{scopeStage, arbitrationStage} {
		t.Run(stage, func(t *testing.T) {
			s, r := disputedCandidate(t, "repair", "optional")
			r.Carried = map[string]string{"old": "fixed"}
			if stage == arbitrationStage {
				s.advance(r, time.Now())
			}
			last := len(r.Assignments) - 1
			missing := s.invocation(r.Assignments[last])
			if stage == scopeStage {
				missing.ReviewTask.ScopeReport = nil
			} else {
				missing.State, missing.Stopped, missing.ReviewTask.Sealed = ended, true, 1
			}
			s.advance(r, time.Now())
			if r.Conclusion != v1.Conclusion_CONCLUSION_INCONCLUSIVE || len(s.Assignments) != 0 {
				t.Fatal("incomplete work granted a correction", r)
			}
			err := s.authorizeDiscovery(&v1.DiscoveryGrant{Candidate: r.Candidate, Risk: "lost report"}, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			next := s.lastReview(s.candidate(r.Candidate))
			if next == r || next.Stage != stage || len(next.Assignments) != last+1 || len(next.Discovered) != 0 ||
				!slices.Equal(next.Blockers, []string{"repair", "optional"}) ||
				!slices.Equal(next.Assignments[:last], r.Assignments[:last]) || next.Carried["old"] != "fixed" {
				t.Fatal("did not preserve the frozen ledger and sealed work", next)
			}
			replacement := s.invocation(next.Assignments[last])
			task := replacement.ReviewTask
			if replacement == missing || s.authorized(missing) || !s.authorized(replacement) ||
				task.Scope != missing.ReviewTask.Scope || !slices.Equal(task.Claims, missing.ReviewTask.Claims) ||
				task.Expectations != "" || task.ScopeReport != nil || len(task.Verdicts) != 0 {
				t.Fatal("replacement must start fresh", replacement)
			}
			if stage == scopeStage {
				task.Expectations, task.ScopeReport = "no approvals", &v1.ScopeReport{}
				sealCandidateTask(replacement)
				s.advance(next, time.Now())
				if next.Stage != arbitrationStage {
					t.Fatal("lost the sealed concern", next)
				}
				replacement = s.invocation(next.Assignments[last+1])
			}
			if err := s.verdict(
				replacement.ReviewTask,
				&v1.Verdict{Finding: "repair", Result: correctClaim, Evidence: "necessary"},
			); err != nil {
				t.Fatal(err)
			}
			sealCandidateTask(replacement)
			s.advance(next, time.Now())
			if len(s.Assignments) != 2 || next.Conclusion != v1.Conclusion_CONCLUSION_CHANGES_REQUESTED {
				t.Fatal("lost corrections on recovery", next)
			}
		})
	}
}

func TestCandidateScopeInvalidSubject(t *testing.T) {
	for _, alias := range []string{"0", "01", "2", "fix"} {
		s, r := disputedCandidate(t, "fix")
		s.invocation(r.Assignments[1]).ReviewTask.ScopeReport.Concerns[0].Subjects = []string{alias}
		s.advance(r, time.Now())
		if r.Conclusion != v1.Conclusion_CONCLUSION_INCONCLUSIVE || len(s.Assignments) != 0 {
			t.Fatal("invalid alias granted work", alias, r)
		}
	}
}

func TestCandidateScopeUpgradeDuringInvestigation(t *testing.T) {
	s, r := candidateLedger("fix", "trace")
	m := s.invocation(r.Assignments[0])
	m.ReviewTask.RequireExpected = false
	m.ReviewTask.Verdicts = []*v1.Verdict{
		candidateVerdict("fix", correctClaim, ""),
		candidateVerdict("trace", investigateClaim, ""),
	}
	sealCandidateTask(m)
	s.advance(r, time.Now())
	trace := s.invocation(r.Assignments[1])
	trace.ReviewTask.Verdicts = []*v1.Verdict{{Finding: "trace", Result: confirmedClaim, Evidence: "reachable"}}
	sealCandidateTask(trace)
	s.advance(r, time.Now())
	judge := s.invocation(r.Assignments[2])
	if !judge.ReviewTask.RequireExpected {
		t.Fatal("new Assessment must request expected")
	}
	judge.ReviewTask.Verdicts = []*v1.Verdict{candidateVerdict("trace", dismissClaim, "")}
	sealCandidateTask(judge)
	s.advance(r, time.Now())
	if r.Conclusion != v1.Conclusion_CONCLUSION_CHANGES_REQUESTED || len(r.Assignments) != 3 {
		t.Fatal("attempted comparison without a pre-upgrade obligation", r)
	}
}

func TestCandidateScopeRetestObligation(t *testing.T) {
	s, r := disputedCandidate(t, "optional", "required")
	s.advance(r, time.Now())
	judge := s.invocation(r.Assignments[3])
	if err := s.verdict(
		judge.ReviewTask,
		&v1.Verdict{Finding: "optional", Result: dismissClaim, Evidence: "outside scope"},
	); err != nil {
		t.Fatal(err)
	}
	sealCandidateTask(judge)
	s.advance(r, time.Now())
	k := &v1.Candidate{Generation: 1, Assembler: "render", Revision: "corrected",
		Submission: &v1.Submission{Id: "replacement", Changes: []string{"render"}}}
	s.Candidates = append(s.Candidates, k)
	s.beginReview(k, s.change("render").Engineer, "", time.Now())
	next := s.lastReview(k)
	next.Delta = &v1.ReviewPlan{}
	s.converge(next)
	prompt, err := s.candidatePrompt(t.Context(), s.invocation(next.Execution))
	if err != nil || !strings.Contains(prompt, "allow required") || !strings.Contains(prompt, "failure required") ||
		strings.Contains(prompt, "allow optional") {
		t.Fatal("retest needs original claim and retained obligation", err, prompt)
	}
}

func TestCandidateScopeNewAssessmentAfterLegacyQuestion(t *testing.T) {
	s, r := candidateLedger("trace")
	m := s.invocation(r.Assignments[0])
	m.ReviewTask.RequireExpected = false
	m.ReviewTask.Verdicts = []*v1.Verdict{candidateVerdict("trace", investigateClaim, "")}
	sealCandidateTask(m)
	s.advance(r, time.Now())
	trace := s.invocation(r.Assignments[1])
	trace.ReviewTask.Verdicts = []*v1.Verdict{
		{Finding: "trace", Result: confirmedClaim, Evidence: "reachable on restart"},
	}
	sealCandidateTask(trace)
	s.advance(r, time.Now())
	judge := s.invocation(r.Assignments[2])
	judge.ReviewTask.Verdicts = []*v1.Verdict{candidateVerdict("trace", correctClaim, "survive restart")}
	sealCandidateTask(judge)
	s.advance(r, time.Now())
	if r.Stage != scopeStage {
		t.Fatal("a legacy question bypassed review of a new obligation", r)
	}
	for _, id := range r.Assignments[3:] {
		i := s.invocation(id)
		i.ReviewTask.Expectations = "recover"
		i.ReviewTask.ScopeReport = &v1.ScopeReport{Concerns: []*v1.ScopeConcern{{
			Subjects: []string{"1"}, Basis: "optional", Counterexample: "queue already drained",
		}}}
		sealCandidateTask(i)
	}
	s.advance(r, time.Now())
	prompt, err := s.candidatePrompt(t.Context(), s.invocation(r.Assignments[5]))
	if err != nil || !strings.Contains(prompt, "reachable on restart") {
		t.Fatal("missing investigation behind disputed Assessment", err, prompt)
	}
}

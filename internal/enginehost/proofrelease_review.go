package enginehost

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// releaseStage is the lifecycle stage whose claims an installed ReleaseJudge reviews.
const releaseStage = "release"

// ReleaseClaim is one receiving judgment of a release review: the joint applicability request the coordinator bound
// for one release obligation, with its citations, and the cited expectation whose assertion the review judges.
type ReleaseClaim struct {
	Judgment    proof.Judgment
	Expectation *proof.Record
}

// ReleaseVerdict is the host-bound answer for one ReleaseClaim. Decision is the applicability decision. Verdicts is
// set only when the observation applies. Err refuses this claim alone and grants it nothing.
type ReleaseVerdict struct {
	Correction *CandidateCorrectionError
	Decision   *proof.Record
	Verdicts   *v1.ProofRecord_Verdicts
	Err        error
}

// CandidateCorrectionError carries a blocking reviewer's decision to return the
// integrated candidate. It is actionable only after rechecking live authority.
type CandidateCorrectionError struct {
	Change, Candidate, Step, Findings string
}

func (c *CandidateCorrectionError) Error() string {
	return fmt.Sprintf("review %s returned candidate %s for correction: %s", c.Step, c.Candidate, c.Findings)
}

func (c *CandidateCorrectionError) Unwrap() error { return proof.ErrInvalid }

// ReleaseJudge reviews the integrated release candidate and judges every claim it is given in one read-only
// verifier step. The production controller installs one on the ProofCoordinator. When installed it is the only
// judge of release claims, so no release verdict is recorded without the integrated review.
type ReleaseJudge interface {
	JudgeRelease(ctx context.Context, auth proof.RunAuthority, claims []ReleaseClaim) ([]ReleaseVerdict, error)
}

// ReleaseRequirement is one agreed Requirement, as the live delivery records it.
type ReleaseRequirement struct {
	ID    string `json:"id"`
	Claim string `json:"claim"`
}

// ReleaseStep is one publication effect of the release, with its destination and how it is undone.
type ReleaseStep struct {
	Step   string `json:"step"`
	Target string `json:"target"`
	Undo   string `json:"undo"`
}

// ReleaseEpicReview identifies the independent step that already judged
// a gate-output duty on this candidate.
type ReleaseEpicReview struct {
	Name     string `json:"name"`
	Step     string `json:"step"`
	Revision string `json:"revision"`
	Verdict  string `json:"verdict"`
}

// ReleaseFinding is one result an earlier release review left unresolved: a blocking challenge under its duty, or what
// kept a claim from a clean success. Index is its place among the findings of one brief, set when a review is asked.
type ReleaseFinding struct {
	Index     int    `json:"index,omitempty"`
	Duty      string `json:"duty,omitempty"`
	Challenge string `json:"challenge,omitempty"`
	Finding   string `json:"finding"`
}

// ReleasePriorReview attributes unresolved findings to the earlier review step and the candidate it judged.
type ReleasePriorReview struct {
	Step     string           `json:"step"`
	Revision string           `json:"revision"`
	Findings []ReleaseFinding `json:"findings"`
	// Pending marks the Change's newest release review while no return of its candidate is recorded, so its request for
	// the Engineer can still be acted on (see returnedReview).
	Pending bool `json:"-"`
}

// PriorReleaseReview reads what the completed release review step left unresolved, and reports whether it left anything.
// Checks holds the captures its comparisons name. A pair said to hold stays unresolved when its captures are absent.
func PriorReleaseReview(step store.StepRow, checks ...store.NodeCheck) (ReleasePriorReview, bool) {
	prior := ReleasePriorReview{Step: step.ID, Revision: step.Revision}
	var answer releaseAnswer
	if err := json.Unmarshal([]byte(step.Result), &answer); err != nil {
		prior.Findings = []ReleaseFinding{{Finding: "The stored review cannot be read: " + err.Error()}}
		return prior, true
	}
	for _, ch := range answer.Challenges {
		if ch.Blocking {
			prior.Findings = append(prior.Findings,
				ReleaseFinding{Duty: ch.Duty, Challenge: ch.Challenge, Finding: ch.Finding})
		}
	}
	for _, claim := range answer.Claims {
		// A blocking challenge already states why the claims it names stay open.
		if text := claim.unresolved(); text != "" && !answer.blocks(claim.Index) {
			prior.Findings = append(prior.Findings, ReleaseFinding{Finding: text})
		}
	}
	prior.Findings = append(prior.Findings, answer.priorComparisons(step, checks)...)
	// A return solely on an earlier finding has no new challenge to
	// repeat, but its step still identifies a decision awaiting recovery.
	return prior, len(prior.Findings) > 0 || answer.ReturnToEngineer && len(answer.PriorFindings) > 0
}

// ReleaseBrief is the compact, host-read context of one release review, encoded in reading order. The agreement, the
// candidate with its destination and the duties come first, so the reviewer can derive its challenges from them. What
// earlier reviews found, the Change's own approach and skips, and the retained evidence follow. The reviewer reads
// anything else through its tools. An absent optional part is omitted, along with its instruction.
type ReleaseBrief struct {
	Commissioned  bool                 `json:"commissioned,omitempty"`
	Design        string               `json:"design"`
	Contract      string               `json:"contract"`
	Original      string               `json:"original"`
	Effective     string               `json:"effective"`
	Authorized    string               `json:"authorized"`
	Requirements  []ReleaseRequirement `json:"requirements"`
	Intent        string               `json:"intent"`
	Exclusions    []string             `json:"exclusions"`
	Change        string               `json:"change"`
	Repository    string               `json:"repository"`
	Candidate     string               `json:"candidate"`
	Origin        string               `json:"origin"`
	Tip           string               `json:"tip"`
	AgreementBase string               `json:"agreementBase"`
	ExecutionBase string               `json:"executionBase"`
	Target        string               `json:"target"`
	Steps         []ReleaseStep        `json:"steps"`
	Authority     string               `json:"authority"`
	Director      string               `json:"director"`
	Duties        []ReleaseDuty        `json:"duties"`
	PriorReviews  []ReleasePriorReview `json:"priorReviews,omitempty"`
	EpicReviews   []ReleaseEpicReview  `json:"epicReviews,omitempty"`
	Approach      string               `json:"approach"`
	Skips         []kinds.PlannedSkip  `json:"skips,omitempty"`
	GateOutput    string               `json:"gateOutput,omitempty"`
	BeforeAfter   string               `json:"beforeAfter"`
	Comparisons   []ReleaseComparison  `json:"comparisons,omitempty"`
}

// releaseReviewMarker opens the instruction of every integrated release review prompt.
const releaseReviewMarker = "Integrated release review."
const executionField = "execution"

// releaseSources returns the challenge sources an integrated release review must cover.
func releaseSources() []string { return []string{"agreement", "risk", "destination", "before-after"} }

const releasePriority = `Owner (2026-12-17): "We should only test deltas that we believe might have shifted." ` +
	`Owner-agreed decision 0009 (2026-12-18): "Preserve independent review of the integrated candidate even for an ` +
	`excellent writer." "A syntactically valid response or successful command cannot grant substantive approval. ` +
	`Retain required independence and an explicit verdict for each obligation."`

const releaseInstruction = releaseReviewMarker + " You are the fresh independent reviewer of this release " +
	"candidate and the verifier of every release claim below, in one read-only investigation of conformance, " +
	"security, performance, and reliability and engineering quality. " +
	"Start from the accepted agreement in Release and derive the challenges that would expose a broken promise. " +
	"Only then read approach and beforeAfter, which include the authors' accounts, and test those accounts. " +
	"Inspect the actual diff this publication makes at its destination, from origin to candidate, and the whole " +
	"Change from agreementBase to candidate, with git in this workspace. Check the release steps, their targets and " +
	"undo. Read the cited records, including each named test's outputs, with proof_get at the pinned snapshot, and " +
	"gather any further evidence you need with your read-only tools. " +
	"Release duties are every responsibility this review carries, including required specialists. Check each " +
	"duty's must, mustNot and prompt, and answer it with at least one challenge. Return challenges from every " +
	"source: agreement, risk (missing, unsafe, brittle or operationally expensive behavior), destination and " +
	"before-after. In each finding cite the code, record or output that shows it. Mark a challenge blocking only " +
	"when it must stop this release, and list in its claims every claim index it affects. Each claim a blocking " +
	"challenge names must carry that finding in reviewUncertainties or a non-SUCCEEDED assertion. Give non-blocking caveats in " +
	"findings. Explain your overall release decision in reason. Return exactly one entry per claim index. For each claim: "

// releaseSkipInstruction is given only to a review whose brief has skips.
const releaseSkipInstruction = "The skips field lists checks and the reasons they were omitted " +
	"before any diff existed. Under the owner's words above, read the paths the actual diff changes and judge whether " +
	"each skip's premise survives them. When a skip left unchecked something the diff could have shifted, return a " +
	"blocking before-after challenge naming every claim it leaves unsupported."

// ReviewRelease asks one read-only verifier to review the integrated release candidate and to judge every claim,
// each against its own observation and expectation. The host binds every identity and duty before asking. A malformed
// or incomplete review refuses every claim, and an unanswered duty is incomplete. A malformed or self-contradicting
// claim judgment refuses that claim alone. Every refusal names its defect and the reviewer step, whose result keeps
// what the reviewer found.
func (m ProofModel) ReviewRelease(
	ctx context.Context,
	brief ReleaseBrief,
	claims []ReleaseClaim,
) ([]ReleaseVerdict, error) {
	if err := m.bindRelease(brief, claims); err != nil {
		return nil, err
	}
	names := m.releaseNames(ctx, brief, claims)
	if returned, err := m.returnedReview(ctx, names, brief, claims); err != nil || returned != nil {
		return returned, err
	}
	prior := indexFindings(&brief)
	schema, err := releaseSchema(brief.Duties, len(brief.Comparisons) > 0, len(prior) > 0, brief.Commissioned)
	if err != nil {
		return nil, err
	}
	id, err := m.startRelease(ctx, names, brief, claims, schema)
	if err != nil {
		return nil, err
	}
	result, err := m.awaitResult(ctx, id)
	if err != nil {
		return nil, err
	}
	return releaseVerdicts(id, result, brief, prior, claims)
}

// releaseVerdicts binds the result of review step id to the brief and claims it was asked about.
func releaseVerdicts(
	id, result string, brief ReleaseBrief, prior []priorFinding, claims []ReleaseClaim,
) ([]ReleaseVerdict, error) {
	var answer releaseAnswer
	if err := json.Unmarshal([]byte(result), &answer); err != nil {
		return nil, fmt.Errorf("release review step %s returned no review: %w: %w", id, err, proof.ErrInvalid)
	}
	if defect := answer.incomplete(len(claims), brief.Duties); defect != "" {
		return nil, fmt.Errorf("release review step %s is incomplete: %s: %w", id, defect, proof.ErrInvalid)
	}
	defects := slices.Concat(rowDefects(comparisonRow, len(brief.Comparisons), answer.Comparisons),
		rowDefects(priorFindingRow, len(prior), answer.PriorFindings))
	if len(defects) > 0 {
		return nil, fmt.Errorf("release review step %s is incomplete: %s: %w", id, strings.Join(defects, "; "),
			proof.ErrInvalid)
	}
	report, findings := answer.comparisonResults(brief.Comparisons)
	disposed, open := answer.priorResults(prior)
	doubts := open
	summary := answer.summary(id, brief.EpicReviews) + report + disposed
	for _, finding := range findings {
		doubts = append(doubts, finding.Challenge+" "+finding.Finding)
	}
	out := make([]ReleaseVerdict, len(claims))
	for i, c := range claims {
		out[i] = answer.verdict(id, summary, doubts, i+1, c)
	}
	if correctionErr := answer.routeCorrection(brief, id, out, open); correctionErr != nil {
		return nil, correctionErr
	}
	return out, nil
}

func (a releaseAnswer) routeCorrection(brief ReleaseBrief, id string, out []ReleaseVerdict, open []string) error {
	if !a.ReturnToEngineer {
		return nil
	}
	findings := slices.Clone(open)
	for _, ch := range a.Challenges {
		if ch.Blocking {
			findings = append(findings, fmt.Sprintf("%s: %s — %s", ch.Duty, ch.Challenge, ch.Finding))
		}
	}
	if !brief.Commissioned || len(findings) == 0 {
		return fmt.Errorf(
			"release review step %s needs an Engineer and a blocking finding to request correction: %w",
			id,
			proof.ErrInvalid,
		)
	}
	request := &CandidateCorrectionError{
		Change: brief.Change, Candidate: brief.Candidate, Step: id, Findings: strings.Join(findings, "\n"),
	}
	for i := range out {
		if out[i].Err != nil {
			return out[i].Err
		}
		// An unresolved prior finding blocks the whole candidate.
		if len(open) > 0 || a.blocks(i+1) {
			out[i].Correction = request
		}
	}
	return nil
}

// bindRelease requires every claim to be a bound joint request of this session's actor on one shared candidate, one
// claim per obligation, and the brief to describe that same Change and candidate and to carry at least one duty, each
// named once and each with something to check. A brief without duties would drop every reviewer it stands in for.
func (m ProofModel) bindRelease(brief ReleaseBrief, claims []ReleaseClaim) error {
	if len(claims) == 0 {
		return proof.ErrInvalid
	}
	scope := claims[0].Judgment.Request.GetScope()
	seen := map[string]bool{}
	for _, c := range claims {
		req := c.Judgment.Request
		if !m.bound(req) {
			return proof.ErrForbidden
		}
		obligation := req.GetRequest().GetReceiver().GetObligation()
		if !assessBound(c.Judgment, c.Expectation) || !proto.Equal(req.Scope, scope) || obligation == "" ||
			seen[obligation] {
			return proof.ErrInvalid
		}
		seen[obligation] = true
	}
	if brief.Change != scope.GetChange() || brief.Candidate != scope.GetCandidate() {
		return proof.ErrInvalid
	}
	if err := brief.validateDuties(); err != nil {
		return err
	}
	return brief.validateComparisons()
}

func (brief ReleaseBrief) validateDuties() error {
	if len(brief.Duties) == 0 {
		return fmt.Errorf("release brief carries no review duty: %w", proof.ErrInvalid)
	}
	duties := map[string]bool{}
	for _, d := range brief.Duties {
		if blank(d.Name) || duties[d.Name] || len(d.Must) == 0 && len(d.MustNot) == 0 {
			return fmt.Errorf("release duty %q is unnamed, repeated or has nothing to check: %w", d.Name,
				proof.ErrInvalid)
		}
		duties[d.Name] = true
	}
	for _, review := range brief.EpicReviews {
		if blank(review.Name) || blank(review.Step) || review.Revision != brief.Candidate || review.Verdict != "holds" {
			return fmt.Errorf(
				"no passing specialist step for %q on %s: %w",
				review.Name,
				brief.Candidate,
				proof.ErrInvalid,
			)
		}
	}
	return nil
}

// releasePrompt gives review step id its instructions, brief and claims, with proof reads pinned to that step.
func (m ProofModel) releasePrompt(
	ctx context.Context, id string, brief ReleaseBrief, claims []ReleaseClaim,
) (string, error) {
	access := m.Access
	access.PromptSession = id
	role, err := proof.BuildContext(ctx, m.Reader, access, "release reviewer",
		&v1.ProofsGetRequest{Version: proof.Version, Root: &v1.ProofsGetRequest_Change{Change: brief.Change}})
	if err != nil {
		return "", fmt.Errorf("release review context: %w", err)
	}
	data, err := json.Marshal(brief)
	if err != nil {
		return "", fmt.Errorf("release brief: %w", err)
	}
	var b strings.Builder
	b.WriteString(releaseInstructions(brief))
	fmt.Fprintf(
		&b,
		"%s An omitted source scope matches the receiver scope.\n%s\n",
		proofJudgeReads(role.Query.GetChange()),
		judgePin(role),
	)
	fmt.Fprintf(&b, "Release %s\n", data)
	for i, c := range claims {
		b.WriteString(proofJudgeFacts(c.Judgment))
		fmt.Fprintf(&b, "Claim %d expectation %q\nRequest %s\nCitations %q\n", i+1, c.Expectation.Id,
			judgeRequest(c.Judgment.Request), citationIDs(c.Judgment))
	}
	b.WriteString(releaseEnding)
	return b.String(), nil
}

// releaseInstructions is what the prompt asks before it gives any evidence.
func releaseInstructions(brief ReleaseBrief) string {
	var b strings.Builder
	fmt.Fprintf(
		&b,
		"%s\n%s\n%s%s\n",
		proofPriority+judgeAuthority,
		releasePriority,
		releaseInstruction,
		assessInstruction,
	)
	if brief.Commissioned {
		b.WriteString("Owner decision 0015 (2026-12-22): one responsible Engineer owns corrections. " +
			"For a concrete defect in this candidate set returnToEngineer to true and name the blocking challenge, " +
			"evidence and affected claims. For a defect that persists, use the unresolved priorFindings entry alone. " +
			"Send unresolved authority or missing review evidence through the ordinary refusal.\n")
	}
	if len(brief.PriorReviews) > 0 {
		b.WriteString(releasePriorInstruction + "\n")
	}
	if len(brief.EpicReviews) > 0 {
		b.WriteString(
			"Each epicReviews entry names a specialist duty and the step that passed it on this candidate. Challenge any gap you find.\n",
		)
	}
	if brief.GateOutput != "" {
		b.WriteString("Use gateOutput to judge duties that depend on the results of candidate and base checks.\n")
	}
	if len(brief.Skips) > 0 {
		b.WriteString(releaseSkipInstruction + "\n")
	}
	if len(brief.Comparisons) > 0 {
		b.WriteString(releaseComparisonInstruction + "\n")
	}
	return b.String()
}

func assessmentRowsSchema() map[string]any {
	const itemsKey = "items"
	text := map[string]string{nodeType: schemaString}
	doubts := map[string]any{nodeType: schemaArray, itemsKey: text}
	outcome := map[string]any{nodeType: schemaString, enumKey: reviewOutcomes()}
	claim := schemaObjectFields(map[string]any{
		indexField:        map[string]string{nodeType: schemaInteger},
		actionField:       map[string]any{nodeType: schemaString, enumKey: []string{missingOutcome, successOutcome}},
		basisField:        text,
		reasonKey:         text,
		executionField:    outcome,
		assertionField:    outcome,
		"executionReason": text,
		"assertionReason": text,
		reviewDoubtsField: doubts,
	})
	return map[string]any{nodeType: schemaArray, itemsKey: claim}
}

func schemaObjectFields(properties map[string]any) map[string]any {
	const additionalKey, propertiesKey, requiredKey = "additionalProperties", "properties", "required"
	required := make([]string, 0, len(properties))
	for name := range properties {
		required = append(required, name)
	}
	slices.Sort(required)
	return map[string]any{
		nodeType: schemaObject, propertiesKey: properties, requiredKey: required, additionalKey: false,
	}
}

func releaseSchema(duties []ReleaseDuty, compared, corrected, commissioned bool) (string, error) {
	const itemsKey = "items"
	text := map[string]string{nodeType: schemaString}
	names := make([]string, 0, len(duties))
	for _, d := range duties {
		names = append(names, d.Name)
	}
	challenge := schemaObjectFields(map[string]any{
		"source":    map[string]any{nodeType: schemaString, enumKey: releaseSources()},
		"duty":      map[string]any{nodeType: schemaString, enumKey: names},
		"challenge": text,
		"finding":   text,
		"blocking":  map[string]string{nodeType: schemaBoolean},
		claimsField: map[string]any{nodeType: schemaArray, itemsKey: map[string]string{nodeType: schemaInteger}},
	})
	fields := map[string]any{
		statusField:  map[string]any{nodeType: schemaString, enumKey: []string{verdictDone}},
		reasonKey:    text,
		"challenges": map[string]any{nodeType: schemaArray, itemsKey: challenge},
		claimsField:  assessmentRowsSchema(),
	}
	if compared {
		fields[comparisonsField] = comparisonRowsSchema()
	}
	if corrected {
		fields[priorFindingsField] = rowsSchema(map[string]any{
			"resolved": map[string]string{nodeType: schemaBoolean},
		})
	}
	schema := schemaObjectFields(fields)
	if commissioned {
		// Omission leaves a refusal with the normal recovery process.
		fields["returnToEngineer"] = map[string]string{nodeType: schemaBoolean}
	}
	data, err := json.Marshal(schema)
	if err != nil {
		return "", fmt.Errorf("release review schema: %w", err)
	}
	return string(data), nil
}

type releaseChallenge struct {
	Source    string `json:"source"`
	Duty      string `json:"duty"`
	Challenge string `json:"challenge"`
	Finding   string `json:"finding"`
	Blocking  bool   `json:"blocking"`
	Claims    []int  `json:"claims"`
}

type releaseClaimAnswer struct {
	Index               int      `json:"index"`
	Action              string   `json:"action"`
	Basis               string   `json:"basis"`
	Reason              string   `json:"reason"`
	Execution           string   `json:"execution"`
	Assertion           string   `json:"assertion"`
	ExecutionReason     string   `json:"executionReason"`
	AssertionReason     string   `json:"assertionReason"`
	ReviewUncertainties []string `json:"reviewUncertainties"`
}

func (got releaseClaimAnswer) answer() proofAnswer {
	return proofAnswer{
		Status: verdictDone, Reason: got.Reason, Action: got.Action, Basis: got.Basis,
		Execution: got.Execution, Assertion: got.Assertion,
		ExecutionReason: got.ExecutionReason, AssertionReason: got.AssertionReason,
		ReviewUncertainties: got.ReviewUncertainties,
	}
}

// unresolved gives what kept this claim from a clean success, or "" for a clean one.
func (got releaseClaimAnswer) unresolved() string {
	var open []string
	for _, part := range []struct{ name, outcome, reason string }{
		{"applicability", got.Action, got.Reason},
		{executionField, got.Execution, got.ExecutionReason},
		{assertionField, got.Assertion, got.AssertionReason},
	} {
		if part.outcome != successOutcome {
			open = append(open, fmt.Sprintf("%s %s: %s", part.name, part.outcome, part.reason))
		}
	}
	return strings.Join(slices.Concat(open, got.ReviewUncertainties), "; ")
}

type releaseAnswer struct {
	ReturnToEngineer bool                      `json:"returnToEngineer"`
	Status           string                    `json:"status"`
	Reason           string                    `json:"reason"`
	Challenges       []releaseChallenge        `json:"challenges"`
	Claims           []releaseClaimAnswer      `json:"claims"`
	Comparisons      []releaseComparisonAnswer `json:"comparisons"`
	PriorFindings    []releasePriorAnswer      `json:"priorFindings"`
}

func blank(s string) bool { return strings.TrimSpace(s) == "" }

// incomplete checks the review's structure and names its first defect, or returns "" for a complete review: a
// finished explained review, one judgment for each of n claims, and explained challenges from every source that answer
// every duty, each naming one of the duties and only real claims, and a blocking one naming at least one claim.
func (a releaseAnswer) incomplete(n int, duties []ReleaseDuty) string {
	switch {
	case a.Status != verdictDone:
		return fmt.Sprintf("status %q is not done", a.Status)
	case blank(a.Reason):
		return "the review gives no reason"
	case len(a.Claims) != n:
		return fmt.Sprintf("it judges %d claims, not %d", len(a.Claims), n)
	}
	seen := make([]bool, n)
	for _, c := range a.Claims {
		if c.Index < 1 || c.Index > n || seen[c.Index-1] {
			return fmt.Sprintf("claim index %d is unknown or repeated", c.Index)
		}
		seen[c.Index-1] = true
	}
	sources, answered := map[string]bool{}, map[string]bool{}
	for i, ch := range a.Challenges {
		if defect := ch.malformed(n, duties); defect != "" {
			return fmt.Sprintf("challenge %d %s", i+1, defect)
		}
		sources[ch.Source], answered[ch.Duty] = true, true
	}
	var missing []string
	for _, source := range releaseSources() {
		if !sources[source] {
			missing = append(missing, "source "+source)
		}
	}
	for _, d := range duties {
		if !answered[d.Name] {
			missing = append(missing, "duty "+d.Name)
		}
	}
	if len(missing) > 0 {
		return "no challenge answers " + strings.Join(missing, ", ")
	}
	return ""
}

// malformed names what is wrong with one challenge of a review of n claims, or returns "".
func (ch releaseChallenge) malformed(n int, duties []ReleaseDuty) string {
	switch {
	case !slices.Contains(releaseSources(), ch.Source):
		return fmt.Sprintf("has unknown source %q", ch.Source)
	case !slices.ContainsFunc(duties, func(d ReleaseDuty) bool { return d.Name == ch.Duty }):
		return fmt.Sprintf("answers unknown duty %q", ch.Duty)
	case blank(ch.Challenge) || blank(ch.Finding):
		return "gives no challenge or no finding"
	case ch.Claims == nil:
		return "lists no claims"
	case ch.Blocking && len(ch.Claims) == 0:
		return "blocks no claim"
	case slices.ContainsFunc(ch.Claims, func(i int) bool { return i < 1 || i > n }):
		return fmt.Sprintf("names a claim outside 1..%d", n)
	}
	return ""
}

// blocks reports whether a blocking challenge names claim index i.
func (a releaseAnswer) blocks(i int) bool {
	return slices.ContainsFunc(a.Challenges, func(ch releaseChallenge) bool {
		return ch.Blocking && slices.Contains(ch.Claims, i)
	})
}

// summary attributes the integrated review to every claim it judged: the reviewer step that judged it, distinct from
// the Director whose authority the request carries, its conclusion, and each challenge with the duty it answers.
func (a releaseAnswer) summary(step string, reviews []ReleaseEpicReview) string {
	parts := make([]string, 0, len(a.Challenges))
	for _, ch := range a.Challenges {
		part := fmt.Sprintf("[%s] %s: %s (%s)", ch.Source, ch.Challenge, ch.Finding, ch.Duty)
		if ch.Blocking {
			part += fmt.Sprintf(" (blocking claims %v)", ch.Claims)
		}
		parts = append(parts, part)
	}
	summary := "Integrated release review step " + step + ": " + a.Reason + " Challenges: " + strings.Join(parts, "; ")
	for _, review := range reviews {
		summary += fmt.Sprintf(" Specialist %s passed in step %s.", review.Name, review.Step)
	}
	return summary
}

// verdict binds the judgment of claim index i to its own request, as AssessProof binds a single joint answer. A
// refusal names the reviewer step and the claim. Doubts are the review's open comparison and prior
// findings. They rest on the candidate every claim shares, so each verdict carries them as uncertainties, whatever the
// reviewer judged.
func (a releaseAnswer) verdict(step, summary string, doubts []string, i int, c ReleaseClaim) ReleaseVerdict {
	refuse := func(defect string) ReleaseVerdict {
		return ReleaseVerdict{Err: fmt.Errorf("release review step %s claim %d: %s: %w", step, i, defect,
			proof.ErrInvalid)}
	}
	k := slices.IndexFunc(a.Claims, func(r releaseClaimAnswer) bool { return r.Index == i })
	got := a.Claims[k]
	answer := got.answer()
	if blank(answer.Reason) || !answer.assessed(len(c.Judgment.Request.Uncertainties) == 0) {
		return refuse("the judgment is unexplained or incomplete, or claims coverage its request leaves unresolved")
	}
	if a.blocks(i) && proofOutcome(answer.Action) == proofIntact &&
		proofOutcome(answer.Assertion) == proofIntact && len(answer.ReviewUncertainties) == 0 {
		// A blocking finding cannot sit beside a clean success on the claim it blocks.
		return refuse("a blocking challenge names it, yet it is judged a clean success")
	}
	decision, err := answer.decision(c.Judgment)
	if err != nil {
		return ReleaseVerdict{Err: fmt.Errorf("release review step %s claim %d: %w", step, i, err)}
	}
	decision.Reason += " " + summary
	if decision.State == proofMissing {
		return ReleaseVerdict{Decision: decision}
	}
	req := c.Judgment.Request.GetRequest()
	review := &v1.ProofRecord_Request{Receiver: req.Receiver, Operation: &v1.ProofRecord_Request_Review{
		Review: &v1.ProofRecord_Review{
			ObservationIds: []string{req.GetApplicability().ObservationId},
			ExpectationIds: []string{c.Expectation.Id},
		},
	}}
	answer.Uncertainties = slices.Concat(answer.ReviewUncertainties, doubts)
	return ReleaseVerdict{Decision: decision, Verdicts: answer.pair(review, c.Expectation.GetExpectation().Member)}
}

// ReleaseDuty is one responsibility the integrated review carries: its own, or a reviewer of the Change's roster it
// stands in for, with that reviewer's obligations and role text. Every duty is answered by at least one challenge.
type ReleaseDuty struct {
	Name    string   `json:"name"`
	Must    []string `json:"must,omitempty"`
	MustNot []string `json:"mustNot,omitempty"`
	Prompt  string   `json:"prompt,omitempty"`
}

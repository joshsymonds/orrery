package brief

import "slices"

// The delivery roles, spelled as the record and the owner's profiles spell them.
const (
	Director    = "Director"
	Engineer    = "Engineer"
	Implementer = "Implementer"
	Reviewer    = "Reviewer"
	Shipper     = "Shipper"
)

// DefaultProfile returns the profile a role runs with when the owner names none. The Shipper has no default, so the
// owner must supply one. A name that is not a role has none either.
func DefaultProfile(role string) string {
	switch role {
	case Director:
		return "astra-high"
	case Engineer:
		return "opus-high"
	case Implementer:
		return "haiku-medium"
	case Reviewer:
		return "opus-high"
	default:
		return ""
	}
}

// statuses returns the words role may return, or nil when role is not a delivery role.
func statuses(role string) []string {
	const blocked = "blocked"
	switch role {
	case "Review decision":
		return statuses(Reviewer)
	case Director, Implementer:
		return []string{"done", blocked}
	case Engineer:
		return []string{"ready", blocked}
	case Reviewer:
		return []string{"accepted", "changes_requested", "inconclusive"}
	case Shipper:
		return []string{"released", blocked}
	default:
		return nil
	}
}

func (v view) duty() string {
	if v.i.Discussion {
		return "Clarify the agreement with the owner. Work needs owner authorization."
	}
	switch v.i.Role {
	case Director:
		return "Commission independent Changes together and resolve interactions. Released means published. Judge outcomes " +
			"against the whole agreement. Route defects to Engineers. On blocked, weigh evidence and doubts. " +
			"Consider other approaches or conditions. Retry only with reason to expect progress. Keep other work moving. " +
			"Record real waits and end this step until signaled. Ask only for owner decisions."
	case Engineer:
		const triage = "Keep required checks. Reassess changed inputs and interactions after corrections. Reuse applicable evidence and target gaps. Check run conditions. " +
			"Fix reproducible failures. If unrelated tests slow together, try the same revision under comparable " +
			"healthy conditions before changing shared infrastructure. Separate independent performance work."
		if len(v.d.Sources) > 0 {
			return "You own this combination of accepted Candidates through correction. Merge every source commit, keep " +
				"what each one does, and change only what makes them work together. Retain the failing example that " +
				"shows the problem. Submit the committed result for its own checks and Review. The owner decides what " +
				"the sources leave open. " + triage
		}
		return "Own this Change through correction. Check Assignments first. Work directly or delegate. " +
			"Inspect and integrate contributions before resubmitting. Work test-first where applicable. Keep the " +
			"failing example, control or measurement. Label later comparisons retrospective. Avoid unrequested limits. " +
			"Assert behavior, reuse test harnesses and share setup where safe. Return blocked to await an Assignment. " +
			"For decisions ask the Director even while work runs. " + triage
	case Implementer:
		return "Complete this Assignment within its owned paths. Use targeted TDD where applicable, keep the shared examples as " +
			"strict as they are and commit usable work, even when it is partial. State doubts and gaps plainly."
	case Reviewer:
		return "Decide independently whether this exact Candidate fulfills the agreement. Use static analysis only. Trace behavior from source. Cover conformance, security, performance, reliability " +
			"and engineering quality, including how its Changes interact. Record defects and leave the software as it " +
			"is."
	default:
		return "Publish this accepted Candidate to its authorized destinations only. After an interrupted attempt, " +
			"publish again to have the destination inspected before anything is repeated. A released return needs a " +
			"confirmed effect at every destination. Report an uncertain effect as uncertain. Health is a separate " +
			"fact: say what is unhealthy or unobserved. Orrery decided when this ships and checks each write again. " +
			"When it waits, record the wait and end this step."
	}
}

func meaning(role string) string {
	switch role {
	case Director:
		return "This only ends the step. Your recorded actions are the decisions."
	case Engineer:
		return "For Review, call submit before returning ready. Otherwise ready offers work for assembly. " +
			"If no useful action remains in scope, commit progress, retain observations and return blocked. " +
			"Say what remains unproven, why retries look unhelpful and what might help, if known. The cause may be unknown."
	case Implementer:
		return "done claims completion. blocked hands back unfinished work."
	case Reviewer:
		return "changes_requested reports concrete defects, as findings or in the summary. inconclusive says " +
			"what you could not establish."
	default:
		return "released claims every destination is confirmed. blocked says what remains."
	}
}

// actions returns the delivery_act actions offered to role, each a complete example followed by what it does.
func (v view) actions() []string {
	const (
		retryReview = `{"retryReview":"candidate-id"} retries failed, inconclusive or disputed Review on unchanged work.`
		observe     = `{"observe":{"text":"what you saw","blueprints":["id"]}} records what you saw. Add artifacts for source references.`
		finding     = `{"finding":{"text":"what it establishes","observations":["id"]}} records a conclusion or doubt.`
		note        = `{"note":"context"} helps a successor.`
		ask         = `{"ask":{"event":"question-id","detail":"question"}} requests a decision.`
		wait        = `{"wait":{"event":"device-ready","detail":"what is missing"}} records a dependency.`
		capture     = `{"capture":{"argv":["./tool","arg"],"blueprints":["id"]}} runs a command, records the result and returns its id.`
		correct     = `{"correct":{"change":"id","finding":"id"}} returns a defect to that Change's Engineer.`
		relate      = `{"relate":{"kind":"companion","change":"id","withDesign":"id","withChange":"id","reason":"why"}} says what ships together. Other kinds: requires, conflicts. {"relate":{"withdraw":"operation-id","reason":"why"}} ends one.`
		request     = `{"request":"candidate-id"} asks for the checks and Review a Candidate still lacks, without repeating any.`
		resolve     = `{"resolve":{"finding":"id","explanation":"why","observations":["id"]}} answers a finding.`
	)
	if v.i.Discussion {
		return []string{note, ask, observe, finding, resolve, wait}
	}
	reviewAction := retryReview
	if !v.agreement.GetSingleReviewer() {
		reviewAction = `{"discovery":{"candidate":"id","risk":"specific remaining risk"}} resumes interrupted work or authorizes remaining Discovery after incomplete Review.`
	}
	switch v.i.Role {
	case Director:
		return []string{
			`{"commission":{"id":"new-id","objective":"outcome","blueprints":["id"],"owned":["path"]}} starts or revises a ` +
				`Change. Own a file, dir/ or . for the repository. Add "revision" for existing work or "integrates" for other Change IDs to assemble. To change only the target, send id and target. "Accepted" stops before publication.`,
			`{"capture":{"release":"id","destination":"authorized destination","argv":["authorized destination","arg"],"blueprints":["id"]}} ` +
				`exercises what was published, records the result and returns its id.`,
			correct,
			`{"retain":{"subject":{"kind":"SUBJECT_KIND_CANDIDATE","id":"id"},"explanation":"why unaffected"}} retains accepted work or a Change (SUBJECT_KIND_CHANGE) after amendment.`,
			`{"fulfill":{"releases":["id"],"observations":["id"],"explanation":"why","limitations":"known gaps"}} ` +
				`records Delivered. Use accounted (subject, explanation) for an omitted Change, Assignment, partial Release or obsolete wait (SUBJECT_KIND_WAIT, operation ID).`,
			`{"answer":{"event":"question-id","detail":"decision"}} answers a question.`,
			`{"guide":{"change":"id","detail":"scope and check owner"}} guides current and replacement Engineers without waiving checks.`,
			reviewAction,

			observe,
			finding,
			resolve,
			note,
			ask,
			wait,
		}
	case Engineer:
		actions := []string{
			capture + ` Set "revision" to the agreed base for comparison. After submit, set "revision" to your Candidate ID and "async" to true for each outstanding required check. Each must pass for acceptance. Return ready with focused evidence and named gaps while checks run.`,
			`{"delegate":{"id":"new-id","title":"short","brief":"goal","owned":["path"]}} starts an Implementer at your committed HEAD. ` +
				`Own files or dir/ within this Change. Set "base" to a full commit ID to override.`,
			`{"answer":{"event":"question-id","detail":"decision"}} answers your Implementer.`,
			`{"assess":{"assignment":"id","explanation":"what to use and why"}} records your decision on returned work.`,
			`{"submit":{"id":"new-id"}} requests Review of committed HEAD only. For assembly, include "changes" with your ID and integrated IDs. Add destinations for a subset of the grant.`,
			relate,
			request,
			observe,
			finding,
			resolve,
			note,
			ask,
			wait,
		}
		if v.agreement.GetSingleReviewer() {
			actions = append(actions, retryReview)
		}
		if len(v.d.Sources) > 0 {
			actions = slices.DeleteFunc(actions, func(a string) bool { return a == relate })
		}
		return actions
	case Implementer:
		return []string{capture, observe, finding, note, ask}
	case Reviewer:
		if v.i.Consultation != "" {
			return []string{observe, finding, note, ask}
		}
		return []string{
			observe,
			finding,
			correct,
			note,
			ask,
			`{"consult":"focused question"} asks a read-only specialist. To await advice use the returned ID as the wait event and return inconclusive.`,
			wait,
		}
	default:
		return []string{
			`{"publish":"authorized destination"} installs there, or confirms what is already installed.`,
			`{"rollout":{"reason":"why"}} examines a stopped rollout again. Add "rollback":["destination"] to restore what it held.`,
			request,
			observe,
			finding,
			note,
			ask,
			wait,
		}
	}
}

// DoneValue identifies the successful completion status for a delivery role.
func DoneValue(role string) string {
	if values := statuses(role); len(values) > 0 {
		return values[0]
	}
	return ""
}

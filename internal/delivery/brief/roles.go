package brief

import (
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/delivery/obligation"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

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
		return "Carry the owner's intent. Commission independent Changes together, resolve their interactions and judge " +
			"the result against the whole agreement. Released means published. Judge the observed outcome and reuse " +
			"earlier evidence where it applies. Route a defect to its Engineer. When something is missing, record the wait " +
			"and end this step: its event starts you again. Ask the owner only what the owner must decide."
	case Engineer:
		if len(v.d.Sources) > 0 {
			return "You own this combination of accepted Candidates through correction. Merge every source commit, keep " +
				"what each one does, and change only what makes them work together. Retain the failing example that " +
				"shows the problem. Submit the committed result for its own checks and Review. The owner decides what " +
				"the sources leave open."
		}
		return "You own this Change through correction. Check existing Assignments first. Integrate parallel fixes before resubmitting. Work directly, or delegate bounded Assignments and integrate " +
			"them. Establish what exists or is missing. Work test-first where that applies, and retain the failing " +
			"example, control or measurement that shows it. Label a comparison made after the work retrospective. " +
			"Keep the design simple. Avoid unrequested limits and policies. Identify what changed and which uncertainty remains. " +
			"Assert observable behavior, reuse test harnesses and share costly setup where isolation and coverage hold. " +
			"Reuse applicable evidence and investigate remaining gaps. Submit a Candidate for Review or " +
			"return a contribution for assembly. Inspect contributions yourself. Return blocked to await an Assignment. For a decision, ask the Director even while work runs."
	case Implementer:
		return "Complete this Assignment within its owned paths. Use targeted TDD where applicable, keep the shared examples as " +
			"strict as they are and commit usable work, even when it is partial. State doubts and gaps plainly."
	case Reviewer:
		return "Decide independently whether this exact Candidate fulfills the agreement. Use static analysis only. Trace behavior from source. Cover conformance, security, performance, reliability " +
			"and engineering quality, including how its Changes interact. Record defects and leave the software as it " +
			"is."
	default:
		if v.investigates() {
			return "Publication of this accepted work is owed and cannot start yet, because authority, a publisher or an " +
				"artifact is missing. Investigate how it can reach its audience, and write nothing by yourself: read the " +
				"agreement, the accepted diff, earlier Releases, the project's instructions (part guidance, " +
				"id candidate-id) and the state of the target. Resolve who the " +
				"owner's words mean, unless that is settled. Record the route as a plan: its steps, their indirect effects and how to tell " +
				"that it worked. Propose the operations that approved commands can do. Ask for the smallest decision that is " +
				"missing. Return blocked with what is still needed."
		}
		return "Bring this accepted Candidate to the outcome the agreement asks for, at authorized destinations only. " +
			"For a routine install, publish and return. Otherwise first read the project's instructions (part guidance, " +
			"id candidate-id or candidate-id/path), which authorize nothing, the diff, earlier Releases, incidents and the " +
			"target as it is. Then record a plan: every resource each step changes, indirect effects included, and the " +
			"claims that would show success. Assess each claim from observations. When reality differs, revise the plan and keep confirmed work. After an " +
			"interruption, publish again to have the destination inspected before anything is repeated. A released " +
			"return needs a confirmed effect at every destination. Report an uncertain effect as uncertain, and say what " +
			"is unhealthy or unobserved. Orrery checks each write again. When it waits, " +
			"record the wait and end this step blocked."
	}
}

func meaning(role string) string {
	switch role {
	case Director:
		return "This only ends the step. Your recorded actions are the decisions."
	case Engineer:
		return "For independent Review, call submit before returning ready. Without submit, ready offers work for assembly. " +
			"Return blocked with what prevents progress."
	case Implementer:
		return "done claims completion. blocked hands back unfinished work."
	case Reviewer:
		return "changes_requested reports concrete defects, as findings or in the summary. inconclusive says " +
			"what you could not establish."
	default:
		return "released claims every destination is confirmed. blocked says what remains."
	}
}

// actions returns what the role can do now. The audience is resolved once, by whoever establishes it first. Then only a
// Director can change it, for the owner. A Shipper that investigates has nothing to publish.
func (v view) actions() []string {
	all := v.roleActions()
	if v.investigates() {
		all = slices.DeleteFunc(all, func(a string) bool {
			return strings.HasPrefix(a, `{"publish"`) || strings.HasPrefix(a, `{"rollout"`)
		})
	}
	operates := v.operates()
	if operates {
		all = slices.DeleteFunc(all, func(a string) bool { return strings.HasPrefix(a, `{"publish"`) })
	}
	if !obligation.Owed(v.d) && !operates || v.i.Discussion || v.i.Role != Director && v.i.Role != Shipper {
		return all
	}
	for n := range all {
		all[n] = strings.Replace(all[n], `"Accepted" stops before publication.`,
			`"Accepted" returns it to you at acceptance, and publication stays owed.`, 1)
	}
	if v.i.Role == Shipper {
		all = append(
			all,
			`{"transition":{"id":"new-id","reason":"why","deadlineSeconds":600,"apply":{"binding":"command id"},`+
				`"changes":[{"kind":"service","id":"api","action":"deploy","expect":"what it has","desired":"what it gets",`+
				`"read":{"binding":"command id"}}]}} plans an operation that is no file installation, with approved commands `+
				`(part assurance, bindings). Name every effect. It runs once its effects are permitted, and answers a wait for the `+
				`id it returns. {"rollout":{"transition":"id","reason":"why"}} answers a stopped one.`,
		)
	}
	resolved := len(obligation.Members(v.d)) > 0
	switch {
	case !obligation.Owed(v.d):
	case !resolved:
		all = append(all, `{"audience":{"source":"what established it","members":[{"target":"name",`+
			`"state":"AUDIENCE_STATE_REQUIRED","destinations":["path or kind:id"]}]}} resolves the audience once and freezes it. `+
			`Name everyone the owner's words could mean. Give a reason with AUDIENCE_STATE_EXCLUDED or `+
			`AUDIENCE_STATE_DEFERRED, and mark an absent one "offline":true. It grants nothing.`)
	case v.i.Role == Director:
		all = append(all, `{"audience":{"source":"why","ownerInstruction":"current owner message verbatim",`+
			`"members":[{"target":"name","state":"AUDIENCE_STATE_EXCLUDED","reason":"why"}]}} carries the owner's change `+
			`to the audience. List only what changes. A deferred member stays owed.`)
	}
	return all
}

// operates reports a Shipper whose Release installs no file, because the project's own operations carry it out.
func (v view) operates() bool {
	return slices.ContainsFunc(v.d.GetReleases(), func(r *v1.Release) bool {
		return r.Execution == v.i.GetId() && len(r.Destinations) > 0 &&
			!slices.ContainsFunc(r.Destinations, func(d string) bool { return !obligation.Guarded(d) })
	})
}

// roleActions returns the delivery_act actions offered to role, each a complete example followed by what it does.
func (v view) roleActions() []string {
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
				`exercises what was published and returns an observation id.`,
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
			capture + ` Add "revision" to run it at the agreed base.`,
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
			`{"plan":{"outcome":"what is owed","steps":[{"id":"id","action":"how","resources":["all it changes"],"requires":["claim"]}],"claims":[{"id":"claim","expected":"what to observe"}],"reason":"why"}} ` +
				`records or replaces the plan. It grants nothing. A write waits for the claims its step requires.`,
			`{"capture":{"argv":["./probe"]}} observes without changing the target, and returns an observation id.`,
			`{"assure":{"claim":"id","standing":"met","explanation":"why","observations":["id"]}} judges a claim. Also failed, unknown.`,
			`{"rollout":{"reason":"why"}} looks at a stopped rollout again. Add "rollback":["destination"] to restore, and "incident":"id" to answer only that stop.`,
			`{"refreshGuidance":{"reason":"why","reassess":["destination or resource"]}} ` +
				`rereads the instructions and pauses work there until you publish, replace it or send "resume":["resource"]. Add "path" for another runbook. "use" (main, branch) or your own "text" decides a conflict.`,
			request,
			observe,
			finding,
			note,
			ask,
			wait + ` Add "until" in Unix milliseconds to continue at that time.`,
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

package interpret

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/reviewers"
	"github.com/joshsymonds/orrery/internal/store"
)

// EpicReviewers is the production Reviewers: the epic-stage reviewers an epic's merged reviewers enable, and the
// read-only step of one of them at a revision of the epic's repository.
type EpicReviewers struct {
	Agreement interface {
		Delivery(context.Context, *v1.DeliveryGetRequest) (*v1.DeliveryRecord, error)
	}
}

// NewEpicReviewers returns the production Reviewers.
func NewEpicReviewers() *EpicReviewers {
	return &EpicReviewers{}
}

// Compile-time check that EpicReviewers satisfies the Reviewers the Runner takes.
var _ Reviewers = (*EpicReviewers)(nil)

// Epic returns the enabled epic-stage reviewers of epic in their merged order, each with its verify switch.
func (EpicReviewers) Epic(epic store.ChangeRow) []kinds.Reviewer {
	stage := reviewers.ForStage(epic.Reviewers, reviewers.StageEpic)
	out := make([]kinds.Reviewer, 0, len(stage))
	for _, rev := range stage {
		out = append(out, kinds.Reviewer{Name: rev.Name, Verify: rev.Verify})
	}
	return out
}

// Start returns the read-only step of the enabled reviewer name, run at revision of epic's repository over the change from
// base. An epic-stage reviewer's step carries the reviewer's agent gate and its inline agents, and its prompt is the epic
// review prompt, headed by the reviewer's own prompt when it is an agent reviewer that sets one. A reviewer that sets
// gate_output has its prompt end with the gate output section (reviewers.GateOutputSection): doneGates, the checks of
// the Done gates that ran at revision, as the candidate runs, and baseRun, the epic's cost checks at its base, as the base
// runs. A reviewer that does not set gate_output gets no section. A release-stage reviewer's step is the same, with the
// release review prompt, which names the promise and the steps of the release. A reviewer enabled at both stages is
// started as an epic-stage reviewer. A name that is not an enabled reviewer of either stage is an error.
func (r EpicReviewers) Start(
	ctx context.Context, epic store.ChangeRow, name, base, revision string, doneGates, baseRun []store.NodeCheck,
) (enginehost.StepStart, error) {
	scopeReview := name == "conformance" || name == "release"
	if scopeReview {
		epic.Decisions = slices.DeleteFunc(
			slices.Clone(epic.Decisions),
			func(d store.EpicDecision) bool { return d.Maker.By != store.MakerOwner },
		)
	}
	var (
		rev    reviewers.Reviewer
		prompt string
	)
	if epicRev, inEpic := namedReviewer(reviewers.ForStage(epic.Reviewers, reviewers.StageEpic), name); inEpic {
		rev, prompt = epicRev, epicStageReviewPrompt(epic, base, revision)
	} else if releaseRev, inRelease := namedReviewer(
		reviewers.ForStage(epic.Reviewers, reviewers.StageRelease), name,
	); inRelease {
		rev, prompt = releaseRev, releaseReviewPrompt(epic, base, revision)
	} else {
		return enginehost.StepStart{}, fmt.Errorf(
			"review %s of epic %s is not an enabled epic-stage or release-stage reviewer", name, epic.ID)
	}
	if scopeReview {
		baseline, readErr := r.ownerBaseline(ctx, epic.ID)
		if readErr != nil {
			return enginehost.StepStart{}, readErr
		}
		if name == "conformance" {
			prompt = withDecisions(prompt, epic)
		}
		prompt += "\n" + baseline + scopeReviewInstruction
	}
	agents, err := rev.Agents()
	if err != nil {
		return enginehost.StepStart{}, fmt.Errorf("review %s: %w", name, err)
	}
	gate := rev.Gate()
	if rev.GateOutput {
		prompt += "\n" + ReviewGateOutput(doneGates, baseRun)
	}
	if rev.Agent != "" && rev.Prompt != "" {
		prompt = rev.Prompt + "\n\n" + prompt
	}
	return enginehost.StepStart{
		ReadOnly:  true,
		Workspace: epic.Repository,
		Revision:  revision,
		AgentGate: &gate,
		Agents:    agents,
		Prompt:    prompt,
		Epic:      epic.ID,
		Role:      "epic-reviewer",
		Purpose:   fmt.Sprintf("Review %s as %s.", build.Slug(epic.ID), name),
	}, nil
}

// ReviewGateOutput renders the same labeled samples for a specialist and a
// release reviewer taking on that duty.
func ReviewGateOutput(doneGates, baseRun []store.NodeCheck) string {
	return strings.Join(reviewers.GateOutputSection(gateRuns(doneGates), gateRuns(baseRun)), "\n")
}

// gateRuns returns each check as a run of the gate output section: labeled with its argv joined by spaces when it has one,
// and with its id when it has none, and carrying its kept stdout and stderr.
func gateRuns(checks []store.NodeCheck) []reviewers.GateRun {
	runs := make([]reviewers.GateRun, 0, len(checks))
	for _, check := range checks {
		label := check.ID
		if len(check.Argv) > 0 {
			label = strings.Join(check.Argv, " ")
		}
		runs = append(
			runs,
			reviewers.GateRun{Label: check.SampleLabel(label), Stdout: check.Stdout, Stderr: check.Stderr},
		)
	}
	return runs
}

// namedReviewer returns the reviewer named name among rs, and whether there is one.
func namedReviewer(rs []reviewers.Reviewer, name string) (reviewers.Reviewer, bool) {
	i := slices.IndexFunc(rs, func(rev reviewers.Reviewer) bool { return rev.Name == name })
	if i < 0 {
		return reviewers.Reviewer{}, false
	}
	return rs[i], true
}

// reviewedChange states the change from base to revision under review, which the worktree is checked out at revision.
func reviewedChange(base, revision string) string {
	return fmt.Sprintf(
		"The change under review is %s..%s; this worktree is checked out at %s. Inspect it with `git diff %s %s`.",
		base, revision, revision, base, revision)
}

const mustNotShipHeading = "Must Not Ship:"

// releaseReviewPrompt renders the prompt of a release review step: the epic, the promise its release makes, each release
// step with its target, its undo and the kind it runs as when it names one, its Must Not Ship entries, the epic's
// own change from base, where the candidate revision meets origin's main, to revision (releasedChange), and the epic's
// Decisions section after it (withDecisions).
func releaseReviewPrompt(epic store.ChangeRow, base, revision string) string {
	steps := make([]string, len(epic.ReleaseSteps))
	for i, step := range epic.ReleaseSteps {
		steps[i] = fmt.Sprintf("%s (target %s, undo %s", step.Step, step.Target, step.Undo)
		if step.Kind != "" {
			steps[i] += ", run as code: " + step.Kind
		}
		steps[i] += ")"
	}
	return withDecisions(strings.Join(slices.Concat(
		[]string{
			fmt.Sprintf("Release of epic %s (%s)", epic.ID, epic.Title),
			"The release promises:",
			epic.ReleaseThen,
			"Release steps:",
		},
		epicStageBullets(steps),
		[]string{mustNotShipHeading},
		epicStageBullets(epic.Exclusions),
		[]string{releasedChange(base, revision)},
	), "\n"), epic)
}

// releasedChange states the epic's own change a release reviewer reads: from base, the commit where the candidate
// revision meets origin's main, to revision, which the worktree is checked out at. It is the change the release lands on
// origin's main, and holds none of the changes origin's main made on its own since the epic's base.
func releasedChange(base, revision string) string {
	return fmt.Sprintf(
		"The change under review is the epic's own change as the release lands it on origin's main: %s..%s, from %s, "+
			"where the candidate meets origin's main, to the candidate. It holds none of origin's own changes since the "+
			"epic began. This worktree is checked out at %s. Inspect it with `git diff %s %s`.",
		base, revision, base, revision, base, revision)
}

// epicStageReviewPrompt renders the prompt of an epic-stage review step: the epic and every Requirement it declares,
// its Must Not Ship entries, the amendments of its Requirements' evidence items when it has any (see amendmentBullets),
// the gate-needed changes its tasks declared under the heading that says when each is in scope
// (build.EpicGateChangeItems), and the change from base to revision.
func epicStageReviewPrompt(epic store.ChangeRow, base, revision string) string {
	requirements := make([]string, len(epic.Requirements))
	for i, requirement := range epic.Requirements {
		requirements[i] = requirement.ID + ": " + requirement.Text
	}
	var amendments []string
	if len(epic.Amendments) > 0 {
		amendments = append([]string{"Evidence amendments:"}, epicStageBullets(amendmentBullets(epic.Amendments))...)
	}
	return strings.Join(slices.Concat(
		[]string{fmt.Sprintf("Epic %s (%s)", epic.ID, epic.Title), "Requirements:"},
		epicStageBullets(requirements),
		[]string{mustNotShipHeading},
		epicStageBullets(epic.Exclusions),
		amendments,
		[]string{build.EpicDeclaredHeading},
		epicStageBullets(build.EpicGateChangeItems(epic.Tasks)),
		[]string{reviewedChange(base, revision)},
	), "\n")
}

// amendmentBullets returns one line per amendment of a Requirement's evidence item, so a reviewer reads how the evidence
// of each Requirement changed while the epic ran: `A<seq> <Requirement> by <amender>, <state>: <reason>; prior item:
// <json>; new item: <json>`, with `; refused: <refusal>` after a refused one.
func amendmentBullets(amendments []store.EvidenceAmendment) []string {
	lines := make([]string, 0, len(amendments))
	for _, amended := range amendments {
		line := fmt.Sprintf("A%d %s by %s, %s: %s; prior item: %s; new item: %s", amended.Seq, amended.Requirement,
			amended.Amender, amended.State, amended.Reason, compactItem(amended.Prior), compactItem(amended.Item))
		if amended.State == store.AmendmentRefused {
			line += "; refused: " + amended.Refusal
		}
		lines = append(lines, line)
	}
	return lines
}

// compactItem returns item as compact JSON, or the encoding error's text.
func compactItem(item evidence.Item) string {
	encoded, err := json.Marshal(item)
	if err != nil {
		return "unencodable item: " + err.Error()
	}
	return string(encoded)
}

// epicStageBullets prefixes each item with "- ", or returns the single line "- none" when there are no items.
func epicStageBullets(items []string) []string {
	if len(items) == 0 {
		return []string{"- none"}
	}
	lines := make([]string, len(items))
	for i, item := range items {
		lines[i] = "- " + item
	}
	return lines
}

const scopeReviewInstruction = `
Owner (2026-12-12) “The human should be brought back into the loop only in cases where the acceptance criteria or the contract itself are meaningfully changed or threatened or an implementation would go wildly out of scope (like, we have to actually recode the project in Rust to do this properly).”
Independently trace the cumulative effect in the candidate, including existing integrations and release steps. Compare what the owner receives, must provide or maintain, pays, can no longer do, and is guaranteed against the owner agreement. Check reach beyond the parties and resources it governs. Task declarations, gate needs, planner or Director rationales and passing tests cannot authorize a departure. Allow ordinary implementation choices that preserve the agreement. Cite the term and actual behavior. For a material departure or threat, refuse with the concrete consequence and a remedy that restores the agreement or identifies the specific owner decision needed.`

func (r EpicReviewers) ownerBaseline(ctx context.Context, id string) (string, error) {
	if r.Agreement == nil {
		return "", nil
	}
	d, err := r.Agreement.Delivery(ctx, &v1.DeliveryGetRequest{Change: id})
	if errors.Is(err, store.ErrNoContract) {
		return "Standalone Change. Use its stated terms.", nil
	}
	if err != nil {
		return "", fmt.Errorf("read review agreement: %w", err)
	}
	body := new(enginev1.EpicContract)
	if err = protojson.Unmarshal([]byte(d.GetOwnerBody()), body); err != nil {
		return "", fmt.Errorf("read accepted terms: %w", err)
	}
	return scopeTerms(d, body), nil
}

func scopeTerms(d *v1.DeliveryRecord, body *enginev1.EpicContract) string {
	var b strings.Builder
	fmt.Fprintf(
		&b,
		"Owner agreement %s v%d, base %s. %s\n%s",
		d.Contract,
		d.OwnerVersion,
		body.Base,
		body.Intent,
		body.Care,
	)
	for _, x := range body.Exclusions {
		fmt.Fprintf(&b, "\nExcluded: %s", x)
	}
	for _, x := range body.Premises {
		fmt.Fprintf(&b, "\nPremise: %s (%s)", x.Text, x.IfWrong)
	}
	for _, x := range body.Additions {
		fmt.Fprintf(&b, "\nAddition at %s: %s (cost %s)", x.Location, x.What, x.Cost)
	}
	fmt.Fprintf(&b, "\nRelease: %s", body.ReleaseThen)
	for _, x := range body.Requirements {
		fmt.Fprintf(&b, "\n%s %s", x.Id, x.Text)
		conclusion := x.GetItem().GetConclusion()
		if conclusion == "" {
			conclusion = x.Evidence
		}
		if conclusion != "" && conclusion != x.Text {
			fmt.Fprintf(&b, " (%s)", conclusion)
		}
	}
	for _, a := range d.Decisions {
		switch a.Actor {
		case store.MakerOwner:
			fmt.Fprintf(&b, "\nOwner %s v%d plan %d: %s %s", a.Action, a.Version, a.Plan, a.Quote, a.Reason)
		case store.StageMakerOwnerConversation:
			fmt.Fprintf(&b, "\nRelayed owner words for %s v%d plan %d: %q", a.Action, a.Version, a.Plan, a.Quote)
		}
	}
	return b.String()
}

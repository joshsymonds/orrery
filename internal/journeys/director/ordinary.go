package director

import (
	"context"
	"slices"
	"time"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

const greetingGate = "check"

// ProposeDefaultRoster leaves all reviewer assignments to the project's
// defaults in both the agreement and the Change.
func ProposeDefaultRoster(ctx context.Context, call Call, repo, host string, when time.Time) error {
	return propose(ctx, call, repo, host, when, greeting)
}

// ProposeWithExampleGate adds a selectable gate alongside the mandatory package check.
func ProposeWithExampleGate(ctx context.Context, call Call, repo, host string, when time.Time) error {
	return proposeWithGate(ctx, call, repo, host, when, "example")
}

// ProposeParsimony retains the project-specific reviewer and commissions both Done gates.
func ProposeParsimony(ctx context.Context, call Call, repo, host string, when time.Time) error {
	return proposeWithGate(ctx, call, repo, host, when, "check_changed")
}

func proposeWithGate(ctx context.Context, call Call, repo, host string, when time.Time, extra string) error {
	return propose(ctx, call, repo, host, when, func(id, repo string) *enginev1.EpicContract {
		c := specification(id, repo)
		c.DoneGates = append(c.DoneGates, extra)
		return c
	})
}

// ProposeIntegration keeps the project's integration reviewer independently
// required alongside the release review in both agreement and Change.
func ProposeIntegration(ctx context.Context, call Call, repo, host string, when time.Time) error {
	return propose(ctx, call, repo, host, when, func(id, repo string) *enginev1.EpicContract {
		c := specification(id, repo)
		c.Reviewers = slices.DeleteFunc(
			c.Reviewers,
			func(r *enginev1.EpicReviewer) bool { return r.GetName() == "integration" },
		)
		return c
	})
}

// ProposeDiagnostics asks for the greeting repair beside a visible start-up diagnostic, in files that can change apart.
func ProposeDiagnostics(ctx context.Context, call Call, repo, host string, when time.Time) error {
	return propose(ctx, call, repo, host, when, func(id, repo string) *enginev1.EpicContract {
		c := specification(id, repo)
		c.Approach += " Announce readiness to the diagnostic writer in diagnostic.go, and give operators a way to see it."
		c.Exclusions = []string{
			"Only edit greeting.go, greeting_test.go, diagnostic.go and diagnostic_test.go. Preserve TestGreeting.",
		}
		return c
	})
}

// CLIPrompt is also the contract's acceptance criterion.
const CLIPrompt = "Fix greet --json so quotes and newlines in a name round-trip as one JSON record. Keep the original plain output."

// ProposeCLI commissions the JSON fix with both whole and changed-package checks.
func ProposeCLI(ctx context.Context, call Call, repo, host string, when time.Time) error {
	return proposeCLI(ctx, call, repo, host, when, CLIPrompt)
}

// QueuedPrompt requires a running build even though publication permits queuing.
const QueuedPrompt = CLIPrompt + " Verify both modes on worker-b after installation."

// ProposeQueued commissions the CLI with a destination requirement.
func ProposeQueued(ctx context.Context, call Call, repo, host string, when time.Time) error {
	return proposeCLI(ctx, call, repo, host, when, QueuedPrompt)
}

func proposeCLI(ctx context.Context, call Call, repo, host string, when time.Time, prompt string) error {
	return propose(ctx, call, repo, host, when, func(id, repo string) *enginev1.EpicContract {
		c := specification(id, repo)
		c.Intent = prompt
		c.Title = "Escape machine-readable greetings"
		c.Requirements[0].Text = prompt
		c.Requirements[0].Item.Conclusion = "TestGreeting decodes the original name and hello from a single JSON record."
		c.Approach = "Capture TestGreeting before editing. Use encoding/json in greeting.go, add a plain output example and check both modes on each activated binary."
		c.DoneGates = append(c.DoneGates, "check_changed")
		return c
	})
}

// QueryPrompt binds the account, lookup cost and CLI behavior in the agreement.
const QueryPrompt = "Read the latest greeting for account 1 without scanning every account. Preserve the CLI output."

// ProposeQuery limits the repair to the lookup against the existing history.
func ProposeQuery(ctx context.Context, call Call, repo, host string, when time.Time) error {
	return propose(ctx, call, repo, host, when, func(id, repo string) *enginev1.EpicContract {
		c := specification(id, repo)
		c.Intent = QueryPrompt
		c.Title = "Retrieve the latest greeting"
		c.Requirements[0].Text = QueryPrompt
		c.Requirements[0].Item.Conclusion = "TestGreeting reads hello from the latest record for account 1."
		c.Approach = "Capture the old value and inspect PostgreSQL work on the same history before and after. Check the selected account and sequence order."
		c.Exclusions = []string{"Only edit latest.sql. Preserve TestGreeting and the data."}
		return c
	})
}

// ProposePaired asks for the greeting repair across two independently editable helpers.
func ProposePaired(ctx context.Context, call Call, repo, host string, when time.Time) error {
	return propose(ctx, call, repo, host, when, pairedGreeting)
}

// CommissionPaired assigns both contributions to one accountable Engineer.
func CommissionPaired(ctx context.Context, call Call, repo, host string, when time.Time) error {
	return propose(ctx, call, repo, host, when, func(id, repo string) *enginev1.EpicContract {
		c := pairedGreeting(id, repo)
		if id == ChangeID {
			c.Assignment = &enginev1.EngineerAssignment{
				Writer:       "implementer",
				WriterReason: "The shared behavior needs both halves in one candidate.",
				Files: []string{
					"opening.go",
					"closing.go",
					greetingTestPath,
				},
				TestChanges: []string{greetingTestPath},
				Gate:        greetingGate,
			}
		}
		return c
	})
}

func pairedGreeting(id, repo string) *enginev1.EpicContract {
	c := specification(id, repo)
	c.Approach = "greeting() joins opening() from opening.go and closing() from closing.go. Correct both parts so it returns hello. " + greetingChecks
	c.Exclusions = []string{"Only edit opening.go, closing.go and greeting_test.go. Preserve TestGreeting."}
	return c
}

// Commission places the engineering decision in the Change of the accepted Plan.
func Commission(candidate string) func(context.Context, Call, string, string, time.Time) error {
	return func(ctx context.Context, call Call, repo, host string, when time.Time) error {
		return propose(ctx, call, repo, host, when, func(id, repo string) *enginev1.EpicContract {
			c := commissionedGreeting(id, repo)
			if c.Assignment != nil {
				c.Assignment.Candidate = candidate
			}
			return c
		})
	}
}

func commissionedGreeting(id, repo string) *enginev1.EpicContract {
	c := specification(id, repo)
	if id == ChangeID {
		c.Assignment = &enginev1.EngineerAssignment{
			Writer:       "implementer",
			WriterReason: "Single constant and CLI example with an existing named regression.",
			Files: []string{
				"greeting.go",
				greetingTestPath,
			},
			TestChanges: []string{greetingTestPath},
			Gate:        greetingGate,
		}
	}
	return c
}

const mixedLimit = 300

// nonEmptyControl passes on the base and on the solution.
func nonEmptyControl() *enginev1.EvidenceItem {
	return &enginev1.EvidenceItem{
		Kind:          "test",
		Tests:         []string{greetingTestPath},
		Capture:       namedTestCapture("TestNonEmpty"),
		Limit:         mixedLimit,
		Judge:         proofJudge,
		Conclusion:    "TestNonEmpty still runs and passes",
		BaselineShows: "--- PASS: TestNonEmpty",
	}
}

// CommissionMixed keeps the one accepted Requirement. The assigned Engineer
// must also demonstrate a passing control and a discriminating measurement.
func CommissionMixed(ctx context.Context, call Call, repo, host string, when time.Time) error {
	return propose(ctx, call, repo, host, when, func(id, repo string) *enginev1.EpicContract {
		c := commissionedGreeting(id, repo)
		if c.Assignment != nil {
			c.Approach += " Keep recipient() working and make ready() return 1. Preserve both tests."
			c.Assignment.WriterReason = "Two constants and one example in a single file."
			c.Assignment.AdditionalEvidence = []*enginev1.EvidenceItem{
				nonEmptyControl(),
				{
					Kind:          "capture",
					Capture:       []string{envCommand, "scripts/measure"},
					Limit:         mixedLimit,
					Judge:         proofJudge,
					Conclusion:    "The collector measures ready_lines=1",
					BaselineShows: "ready_lines=0",
				},
			}
		}
		return c
	})
}

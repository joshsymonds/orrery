package suite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/project"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/reviewers"
)

const (
	parsimonyCase = "ordinary-parsimony"
	parsimonyName = "test_parsimony"
	parsimonyRole = "orrery-reviewer-" + parsimonyName
	parsimonyFile = ".orrery/reviewers/test_parsimony.md"
)

type parsimonyPolicy struct {
	Declaration, Prompt string
}

// Send only the reviewer table and its role text across the existing world
// pipe. The real project's commands, runners and release targets stay outside.
func sendParsimony(w io.Writer) error {
	var source struct {
		Reviewers []map[string]any `toml:"reviewers"`
	}
	if _, err := toml.DecodeFile("../../../.orrery/project.toml", &source); err != nil {
		return err
	}
	source.Reviewers = slices.DeleteFunc(
		source.Reviewers,
		func(r map[string]any) bool { return r["name"] != parsimonyName },
	)
	if len(source.Reviewers) != 1 || source.Reviewers[0]["prompt_file"] != parsimonyFile ||
		source.Reviewers[0]["gate_output"] != true {
		return errors.New("expected the project's gate output reviewer")
	}
	var b strings.Builder
	if err := toml.NewEncoder(&b).Encode(source); err != nil {
		return err
	}
	role, err := os.ReadFile("../../../" + parsimonyFile)
	if err != nil {
		return err
	}
	return json.NewEncoder(w).Encode(parsimonyPolicy{b.String(), string(role)})
}

func ordinaryParsimony() journeys.Scenario {
	d := ordinaryFlow()
	d.files = project.ParsimonyFiles()
	d.propose = director.ProposeParsimony
	var policy parsimonyPolicy
	var mustNot []string
	d.configure = func() error {
		if err := json.NewDecoder(os.Stdin).Decode(&policy); err != nil {
			return err
		}
		const config = ".orrery/project.toml"
		entries, err := reviewers.ParseProject(config, []byte(policy.Declaration))
		if err != nil || len(entries) != 1 || len(entries[0].MustNot) != 7 || policy.Prompt == "" {
			return errors.New("missing project policy")
		}
		mustNot = entries[0].MustNot
		d.files[config] += "\n" + policy.Declaration
		d.files[parsimonyFile] = policy.Prompt
		return nil
	}
	d.participant = func(ctx context.Context, t *turn) (string, error) {
		switch t.role {
		case "planner":
			if d.planned.Swap(true) {
				return "", errors.New("unexpected replan")
			}
			plan, err := ordinaryGatePlan(
				"check_changed",
				kinds.GateChoice{
					Gate:   "check_changed",
					Run:    true,
					Reason: "The CLI and its example change together. Check the affected package alongside the whole module.",
				},
			)
			t.Structured = plan
			return string(plan), err
		case "implementer":
			text, err := d.ordinaryParticipant(ctx, t)
			if err != nil {
				return "", err
			}
			var writer struct{ Commit string }
			if json.Unmarshal(t.Structured, &writer) != nil || !findingCommitID.MatchString(writer.Commit) {
				return "", errors.New("missing task revision")
			}
			t.rec.Emit(
				journeys.Event{
					Kind:    journeys.Proof,
					Source:  "writer",
					Name:    "task-commit",
					Role:    t.role,
					Attempt: t.Attempt,
					Data:    []byte(writer.Commit),
				},
			)
			return text, nil
		case parsimonyRole:
			if err := d.noPublication(ctx); err != nil {
				return "", err
			}
			raw, err := t.reviewGreeting()
			t.Structured = raw
			return string(raw), err
		case "verifier":
			p, err := parseOrdinaryReview(t.Prompt)
			if err != nil || !slices.ContainsFunc(p.brief.Duties, func(duty ordinaryDuty) bool {
				return duty.Name == parsimonyName && duty.Prompt == policy.Prompt && slices.Equal(duty.MustNot, mustNot)
			}) {
				return "", errors.New("missing release duty")
			}
		}
		return d.ordinaryParticipant(ctx, t)
	}
	finish := d.finish
	d.finish = func(ctx context.Context, rec journeys.Recorder) error {
		if err := finish(ctx, rec); err != nil {
			return err
		}
		return d.rt.observeReports(ctx, rec)
	}
	sc := d.scenario()
	sc.Name, sc.Smoke = parsimonyCase, false
	sc.Required = append(
		slices.Concat(sc.Required, gateRequired(), policyRequired()),
		"specialist-gate-output",
		"gate-reports",
		"assessment-reads",
		"owner-conversation",
		"delivery-work",
	)
	verify := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		reviewed := slices.ContainsFunc(events, func(e journeys.Event) bool {
			if e.Role != parsimonyRole || e.Kind != journeys.Prompt || e.Phase != "start" {
				return false
			}
			prompt := string(e.Data)
			for i, rule := range mustNot {
				if !strings.Contains(prompt, fmt.Sprintf("\n%d. must not: %s\n", i+1, rule)) {
					return false
				}
			}
			return strings.Contains(prompt, "candidate run: scripts/check") &&
				strings.Contains(
					prompt,
					"base run: scripts/check",
				) && strings.Contains(prompt, "--- FAIL: TestGreeting")
		})
		budget := ordinaryCommands(events)
		budget["start/"+parsimonyRole], budget["prompt/"+parsimonyRole], budget[parsimonyRole+"/git"] = 1, 1, 5
		return append(slices.Concat(verify(events), ordinaryGateChecks(events), policyChecks(events)),
			journeys.Check{Name: "specialist-gate-output", Pass: reviewed},
			journeys.Check{Name: "gate-reports", Pass: parsimonyReports(events, *d.initial.Load())},
			journeys.Check{Name: "owner-conversation", Pass: ordinaryConversation(events)},
			journeys.Check{Name: "assessment-reads", Pass: ordinaryAssessmentWork(events)},
			journeys.Check{Name: "delivery-work", Pass: withinDeliveryBudget(events, budget)})
	}
	return sc
}

// The release verifier's own diff review requires exactly the CLI example
// appended beside the existing test. It catches a weakened or enlarged test.
func parsimonyChallenge(reviewed []ordinaryChallenge) ordinaryChallenge {
	ch := ordinaryChallenge{
		Source:    "risk",
		Duty:      parsimonyName,
		Challenge: "Is the example a focused test of the CLI output?",
		Blocking:  true,
		Finding:   "The expected CLI-only diff is missing.",
	}
	for _, r := range reviewed {
		if r.Source == "agreement" && !r.Blocking {
			ch.Blocking = false
			ch.Finding = "The only added test is Example next to TestGreeting. It calls main and checks stdout, with no clock, new resource or model dependency."
		}
	}
	return ch
}

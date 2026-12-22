package suite

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"

	"google.golang.org/protobuf/encoding/prototext"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
)

const (
	policyCase = "delivery-policy"
	// policyQuestionEvent records one task-stage question the live controller put to a verifier.
	policyQuestionEvent = "task-question"
)

// deliveryPolicy delivers the greeting under the policy a real project
// carries. Task-stage proof, the mandatory gate, the default independent
// reviewers and the integrated review all apply to the same single edit, so
// its work compares directly with ordinary-delivery, delivery-roster and the
// witness cases.
func deliveryPolicy(retry bool) journeys.Scenario {
	d := newDelivery()
	d.installPolicy()
	d.propose = director.ProposeDefaultRoster
	d.participant = d.policyTurn
	if retry {
		d.requestClarification()
	}
	sc := d.scenario()
	sc.Name, sc.Smoke, sc.Groups = policyCase, false, []string{"proof", "delivery"}
	if retry {
		sc.Name, sc.Sad = policyCase+"-retry", true
		sc.Required = append(sc.Required, "retry-decision")
		sc.Groups = append(sc.Groups, "recovery")
	}
	verify := sc.Verdict
	sc.Required = append(sc.Required, gateRequired()...)
	sc.Required = append(sc.Required, policyRequired()...)
	sc.Required = append(sc.Required,
		"task-stages", "stage-recipes", "default-reviewers", "release-credits",
		"assessment-reads", "delivery-work", "verification-work", "owner-conversation",
	)
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		checks := verify(events)
		// The bound task proof replaces the command the roster's floor would
		// otherwise need, so the mandatory Done gate is the only package gate.
		checks = append(checks, gateChecksFor(events, 1)...)
		checks = append(checks, policyChecks(events)...)
		release := withoutTaskQuestions(events)
		if retry {
			var recovered bool
			release, recovered = policyRecovery(events, release)
			checks = append(checks, journeys.Check{Name: "retry-decision", Pass: recovered})
		}
		return append(checks,
			journeys.Check{Name: "task-stages", Pass: taskStages(events)},
			journeys.Check{Name: "stage-recipes", Pass: stageRecipes(events)},
			journeys.Check{Name: "default-reviewers", Pass: rosterDecisions(release)},
			journeys.Check{Name: "release-credits", Pass: rosterCredits(release)},
			journeys.Check{Name: "assessment-reads", Pass: ordinaryAssessmentWork(events)},
			journeys.Check{Name: "delivery-work", Pass: policyWork(events, retry)},
			journeys.Check{Name: "verification-work", Pass: publicationWork(events, policyCounts())},
			journeys.Check{Name: "owner-conversation", Pass: ordinaryConversation(events)},
		)
	}
	return countGoWork(sc, map[string]int{"direct": 3, "recipe": 9, "gate": 1, "checkout": 1})
}

// installPolicy requires the task-stage proof of witnessDelivery on any
// delivery of the greeting project. It keeps the delivery's other files.
func (d *delivery) installPolicy() {
	policy := witnessDelivery().files
	for _, file := range []string{".orrery/proofs.toml", ".orrery/proof-stages.toml"} {
		d.files[file] = policy[file]
	}
}

// policyTurn answers the task-stage questions as the witness cases do and
// leaves every other participant to the roster case.
func (d *delivery) policyTurn(ctx context.Context, t *turn) (string, error) {
	if t.role != "verifier" || ordinaryReviewPrompt(t.Prompt) {
		return d.rosterTurn(ctx, t)
	}
	if err := d.noPublication(ctx); err != nil {
		return "", err
	}
	q, err := readPolicyQuestion(t.Prompt)
	if err != nil {
		return "", err
	}
	raw, err := taskReview(ctx, t)
	if err != nil {
		return "", err
	}
	var answer struct{ Execution, Assertion string }
	if decodeErr := json.Unmarshal(raw, &answer); decodeErr != nil {
		return "", decodeErr
	}
	data, err := json.Marshal(q)
	if err != nil {
		return "", err
	}
	outcome := q.Ask + "/" + q.Obligation
	if answer.Execution != "" {
		outcome += "/" + answer.Execution + "-" + answer.Assertion
	}
	t.rec.Emit(journeys.Event{
		Source: "observer", Kind: journeys.Proof, Name: policyQuestionEvent,
		Role: t.role, Attempt: t.Attempt, Outcome: outcome, Data: data,
	})
	t.Structured = raw
	return string(raw), nil
}

// The questions a task stage asks of its verifier.
const (
	policyIdentify = "identify"
	policyAssess   = "assess"
	policyCommand  = "command"
)

// policyQuestion is what one live request binds. Key is the stage key that
// starts the receiver's consumer ID. Every question about one stage's
// observation shares it, and no two stages do.
type policyQuestion struct {
	Ask        string `json:"ask"`
	Key        string `json:"key"`
	Path       string `json:"path"`
	Phase      string `json:"phase"`
	Obligation string `json:"obligation"`
	Candidate  string `json:"candidate"`
}

func readPolicyQuestion(prompt string) (policyQuestion, error) {
	var q policyQuestion
	_, tail, found := strings.Cut(prompt, "\nRequest ")
	text, _, _ := strings.Cut(tail, "\n")
	var record v1.ProofRecord
	if err := prototext.Unmarshal([]byte(text), &record); !found || err != nil {
		return q, errors.New("task question names no request")
	}
	req := record.GetRequest()
	receiver := req.GetReceiver()
	if receiver.GetTask() != "T1" || receiver.GetScope().GetChange() != director.ChangeID {
		return q, errors.New("task question for another receiver")
	}
	q.Key, _, _ = strings.Cut(receiver.GetConsumerId(), "/")
	q.Phase, q.Obligation = receiver.GetPhase(), receiver.GetObligation()
	q.Candidate = receiver.GetScope().GetCandidate()
	_, evidence, _ := strings.Cut(tail, "\nEvidence ")
	var command struct{ Path, Report string }
	switch {
	case strings.Contains(prompt, witnessAsk):
		q.Ask = policyIdentify
	case req.GetApplicability() == nil || !strings.Contains(prompt, "\nReview expectation "):
		return q, errors.New("coverage and verdict asked apart")
	case json.Unmarshal([]byte(evidence), &command) == nil && command.Report != "":
		q.Ask, q.Path = policyCommand, command.Path
	case strings.TrimSpace(evidence) == "null":
		q.Ask = policyAssess
	default:
		return q, errors.New("unexpected task question")
	}
	return q, nil
}

// Interrupt only identification. Keep the roster, proofs and checks of the
// uninterrupted delivery, including the final positive identification.
func (d *delivery) requestClarification() {
	var asked, retried atomic.Bool
	d.participant = func(ctx context.Context, t *turn) (string, error) {
		switch {
		case t.role == "verifier" && strings.Contains(t.Prompt, witnessAsk):
			if !asked.Swap(true) {
				return identifyGreeting(ctx, t, false)
			}
			if !retried.Load() {
				return "", errors.New("verifier repeated before planner decision")
			}
			moveFact(t, "fresh-identification", "")
		case t.role == "planner" && d.planned.Load():
			if !asked.Load() || !strings.Contains(t.Prompt, witnessDoubt) || retried.Swap(true) {
				return "", errors.New("missing witness doubt or repeated recovery")
			}
			if err := d.unresolvedWitness(ctx); err != nil {
				return "", err
			}
			moveFact(t, "policy-retry", "")
			return retryGreeting(t)
		}
		return d.policyTurn(ctx, t)
	}
}

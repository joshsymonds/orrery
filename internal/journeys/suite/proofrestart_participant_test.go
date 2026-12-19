package suite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"

	"google.golang.org/protobuf/encoding/prototext"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
)

// restartReview is the line ProofModel.AssessProof adds to name the expectation a joint assessment reviews.
var restartReview = regexp.MustCompile(`(?m)^Review expectation (".*")$`)

// Both integration prompts must arrive before shutdown. Stopping on
// the first races its sibling's discovery on the disconnecting node.
type restartRun struct {
	d         *delivery
	restarted atomic.Bool
}

func (r *restartRun) play(ctx context.Context, t *turn) (string, error) {
	if t.role != "verifier" || !stageReview(t.Prompt) || !strings.Contains(t.Prompt, "\nReview expectation ") {
		return r.d.standard(ctx, t)
	}
	a, err := restartAssessment(t.Prompt)
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(a)
	if err != nil {
		return "", fmt.Errorf("proofrestart: encode the assessment: %w", err)
	}
	e := journeys.Event{
		Source: restartSource, Kind: journeys.Proof, Name: restartJudgment, Phase: "end", Role: t.role,
		Attempt: t.Attempt, Outcome: restartHeld, Data: data,
	}
	if a.Task == "" && !r.restarted.Load() {
		t.rec.Emit(e)
		t.Hold = true
		return "", nil
	}
	reply, err := r.d.standard(ctx, t)
	e.Outcome = restartJudged
	if err != nil {
		e.Outcome = "failed"
	}
	t.rec.Emit(e)
	return reply, err
}

// restartAssessment reads the joint assessment a verifier prompt asks for: the request ProofModel.ask closes the
// prompt with, in protobuf text before its citations and evidence lines, and the expectation its review line names.
func restartAssessment(prompt string) (restartAssessed, error) {
	reviews := restartReview.FindAllStringSubmatch(prompt, -1)
	if len(reviews) != 1 {
		return restartAssessed{}, fmt.Errorf("proofrestart: the assessment names %d expectations, want 1",
			len(reviews))
	}
	expectation, err := strconv.Unquote(reviews[0][1])
	if err != nil {
		return restartAssessed{}, fmt.Errorf("proofrestart: read the reviewed expectation: %w", err)
	}
	const tail = 3
	lines := strings.Split(strings.TrimRight(prompt, "\n"), "\n")
	if len(lines) < tail {
		return restartAssessed{}, errors.New("proofrestart: the assessment prompt has no request")
	}
	text, ok := strings.CutPrefix(lines[len(lines)-tail], "Request ")
	if !ok {
		return restartAssessed{}, errors.New("proofrestart: the assessment prompt has no request line")
	}
	rec := new(v1.ProofRecord)
	if err := prototext.Unmarshal([]byte(text), rec); err != nil {
		return restartAssessed{}, fmt.Errorf("proofrestart: read the assessment request: %w", err)
	}
	req := rec.GetRequest()
	a := restartAssessed{
		Request: rec.GetId(), Receiver: req.GetReceiver().GetConsumerId(),
		Phase: req.GetReceiver().GetPhase(), Task: req.GetReceiver().GetTask(),
		Candidate: req.GetReceiver().GetScope().GetCandidate(), Expectation: expectation,
		Observation: req.GetApplicability().GetObservationId(),
	}
	if !a.complete() {
		return restartAssessed{}, fmt.Errorf("proofrestart: the assessment %+v leaves an identity unnamed", a)
	}
	return a, nil
}

// restart is the actor after the owner's Begin. It waits for both held assessments, restarts the controller as
// blockedproof does, node around daemon, and then verifies the delivery and its publication.
func (r *restartRun) restart(ctx context.Context, rec journeys.Recorder) error {
	var first string
	e, err := rec.Await(ctx, func(e journeys.Event) bool {
		if e.Source == restartSource && e.Name == restartJudgment && e.Outcome == restartHeld {
			if first == "" {
				first = e.Attempt
			}
			return first != e.Attempt
		}
		return e.Source == "director" && e.Name == "fulfilled" ||
			e.Name == "turn" && e.Phase == "end" && e.Outcome != "ok"
	})
	if err != nil {
		return err
	}
	if e.Source != restartSource {
		return fmt.Errorf("proofrestart: %s %s %s came before a held assessment", e.Source, e.Name, e.Outcome)
	}
	for _, name := range []string{blockedNodeName, blockedDaemonName} {
		if err := r.d.rt.Stop(ctx, name); err != nil {
			return err
		}
	}
	r.restarted.Store(true)
	for _, name := range []string{blockedDaemonName, blockedNodeName} {
		if err := r.d.rt.Restart(ctx, name); err != nil {
			return err
		}
	}
	return r.d.rt.verifyDelivery(ctx, rec)
}

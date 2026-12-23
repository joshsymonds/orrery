package suite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/witness"
	"github.com/joshsymonds/orrery/internal/stepmcp"
)

// ordinaryObligations are the obligations the fixture's fulfillment binding asks of the one Requirement, sorted: the
// accepted claim and the named project test.
func ordinaryObligations() []string {
	return []string{"accepted-claim", "greeting-test"}
}

// agreementKeyNames are the summary keys a decision copies from plan_get.
func agreementKeyNames() []string {
	return []string{"version", "plan", "pendingSeq"}
}

// ordinaryFulfill is the Director's one combined fulfillment turn on the controller. In its own
// conversation it reads the assessments the controller addresses to it, rules on each from live reads of the cited proof
// at the pinned snapshot, files each answer, and reads again until collection settles. It then judges the combined
// result from a fresh read of the delivery, using the same Director session.
func (d *delivery) ordinaryFulfill(ctx context.Context, t *turn) (string, error) {
	if err := assessOrdinary(ctx, t); err != nil {
		return "", err
	}
	if t.beforeJudgment != nil {
		if err := t.beforeJudgment(); err != nil {
			return "", err
		}
	}
	if d.observation {
		if err := director.AskObservation(ctx, t.call); err != nil {
			return "", err
		}
		t.rec.Emit(journeys.Event{Source: "observer", Kind: journeys.Protocol, Name: "asked"})
		return "Fulfillment waits for the observed first launch.", nil
	}
	return d.judgeTerminal(ctx, t)
}
func (d *delivery) judgeTerminal(ctx context.Context, t *turn) (string, error) {
	if err := director.Judge(ctx, t.call); err != nil {
		return "", err
	}
	d.judged.Store(true)
	t.rec.Emit(journeys.Event{Source: "director", Kind: journeys.Protocol, Name: "combined"})
	return "The released greeting is verified.", nil
}

// outstandingAssessments reads, in the Director's own session, what the controller addresses to it. The read returns
// once something is outstanding or collection has settled.
func outstandingAssessments(ctx context.Context, t *turn) (*v1.ProofsGetResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("assessments: %w", err)
	}
	input, err := json.Marshal(stepmcp.ProofQuery{Contract: director.ContractID, Context: "assessment"})
	if err != nil {
		return nil, fmt.Errorf("encode assessment read: %w", err)
	}
	out, err := t.call(input, "/bin/orrery", "tool", "proof_get")
	if err != nil {
		return nil, errors.New("the Director could not read its assessments")
	}
	page := new(v1.ProofsGetResponse)
	if protojson.Unmarshal(bytes.TrimSpace(out), page) != nil || page.GetContext() == nil {
		return nil, errors.New("proof_get returned no assessment page")
	}
	outcome := "settled"
	switch len(page.GetContext().GetEntries()) {
	case 0:
	case 1:
		outcome = "question"
	case 2:
		outcome = "pair"
	default:
		return nil, errors.New("unexpected additional assessments")
	}
	t.rec.Emit(
		journeys.Event{
			Source:  "observer",
			Kind:    journeys.Protocol,
			Name:    "assessment-page",
			Role:    t.role,
			Attempt: t.Attempt,
			Bytes:   len(out),
			Outcome: outcome,
		},
	)
	return page, nil
}

// answerAssessment rules on one entry the way a verifier rules on the same prompt, from its own reads of the cited
// records, and files the answer with plan_decide action assess at the current agreement, plan and question.
func answerAssessment(ctx context.Context, t *turn, e *v1.ProofsGetResponse_Entry) error {
	schema, prompt, ok := strings.Cut(e.GetReason(), "\n")
	if !ok || !strings.HasPrefix(schema, "Return schema ") || e.GetKey() == "" {
		return errors.New("an assessment entry carries no return schema and question")
	}
	request := e.GetRecord()
	if request.GetId() != e.GetKey() || request.GetRequest().GetApplicability() == nil ||
		!proto.Equal(request.GetRequest().GetReceiver(), e.GetConsumer()) {
		return errors.New("an assessment entry does not match its applicability request")
	}
	// The scripted witness reads a standalone verifier prompt. Supply its closing lines from the entry.
	// Joint assessments carry no inline evidence. The witness reads it at the question's pinned snapshot.
	prompt += fmt.Sprintf("\nRequest %s\nCitations %q\nEvidence null", request, e.GetRelatedKeys())
	answer, err := witness.Choose(ctx, t.call, prompt)
	if err != nil {
		return fmt.Errorf("assess %s: %w", e.GetConsumer().GetObligation(), err)
	}
	keys, err := agreementKeys(t)
	if err != nil {
		return err
	}
	body, err := json.Marshal(struct {
		Request string          `json:"request"`
		Answer  json.RawMessage `json:"answer"`
	}{e.GetKey(), answer})
	if err != nil {
		return fmt.Errorf("encode assessment answer: %w", err)
	}
	input, err := json.Marshal(map[string]any{
		"contract": director.ContractID, "version": keys["version"], "plan": keys["plan"],
		"pendingSeq": keys["pendingSeq"], "action": "assess", "body": string(body),
	})
	if err != nil {
		return fmt.Errorf("encode assess decision: %w", err)
	}
	if _, err = t.call(input, "/bin/orrery", "tool", "plan_decide"); err != nil {
		return fmt.Errorf("the controller refused the assessment of %s", e.GetConsumer().GetObligation())
	}
	return nil
}

// agreementKeys reads the version, plan and pendingSeq a decision copies from the first line of plan_get's summary.
func agreementKeys(t *turn) (map[string]int64, error) {
	input, err := json.Marshal(map[string]string{"contract": director.ContractID})
	if err != nil {
		return nil, fmt.Errorf("encode plan_get: %w", err)
	}
	out, err := t.call(input, "/bin/orrery", "tool", "plan_get")
	if err != nil {
		return nil, errors.New("the Director could not read the delivery summary")
	}
	first, _, _ := strings.Cut(string(out), "\n")
	keys := map[string]int64{}
	for _, field := range strings.Fields(first) {
		key, value, found := strings.Cut(field, "=")
		if !found {
			continue
		}
		if slices.Contains(agreementKeyNames(), key) {
			n, parseErr := strconv.ParseInt(value, 10, 64)
			if parseErr != nil {
				return nil, errors.New("plan_get returned a malformed delivery summary")
			}
			keys[key] = n
		}
	}
	if len(keys) != len(agreementKeyNames()) {
		return nil, errors.New("plan_get returned no agreement keys")
	}
	return keys, nil
}

// The Director gets the request and citations from the entry. A missing observation at the pinned snapshot
// must still reach the controller as a coverage gap, even without the verifier's text copy of those fields.
func TestDirectorAnswersStructuredAssessmentFromPinnedReads(t *testing.T) {
	t.Parallel()
	receiver := &v1.ProofRecord_Consumer{Obligation: "accepted-claim"}
	request := &v1.ProofRecord{
		Id: "apply", Scope: &v1.ProofRecord_Scope{Change: "greeting", Candidate: "tip"},
		Payload: &v1.ProofRecord_Request_{Request: &v1.ProofRecord_Request{
			Receiver: receiver,
			Operation: &v1.ProofRecord_Request_Applicability{Applicability: &v1.ProofRecord_Applicability{
				ObservationId: "obs", SourceManifestId: "manifest", ReceiverManifestId: "manifest",
			}},
		}},
	}
	entry := &v1.ProofsGetResponse_Entry{
		Key: request.Id, Consumer: receiver, RelatedKeys: []string{"obs", "manifest", "exp"},
		Fact: &v1.ProofsGetResponse_Entry_Record{Record: request},
		Reason: "Return schema {}\nCompare both exact manifests. Judge execution separately.\n" +
			"Review expectation \"exp\"\nSnapshot snap index snapshot:\"snap\"",
	}
	var calls, replies bytes.Buffer
	send := json.NewEncoder(&replies)
	for _, reply := range []string{`{"snapshot":"snap"}`, `{"snapshot":"snap"}`, "version=1 plan=1 pendingSeq=0", ""} {
		if err := send.Encode(effect{Output: []byte(reply)}); err != nil {
			t.Fatal(err)
		}
	}
	peer := &turn{send: json.NewEncoder(&calls), read: json.NewDecoder(&replies)}
	if err := answerAssessment(t.Context(), peer, entry); err != nil {
		t.Fatal(err)
	}
	read := json.NewDecoder(&calls)
	for _, id := range []string{"obs", "manifest"} {
		var call action
		var query stepmcp.ProofQuery
		if read.Decode(&call) != nil || json.Unmarshal(call.Input, &query) != nil ||
			query.Change != "greeting" || query.Snapshot != "snap" || query.RecordID != id {
			t.Fatalf("want %s at the pinned snapshot, got %s", id, call.Input)
		}
	}
	var summary, decision action
	var input struct{ Action, Body, Reason string }
	var body struct {
		Request string
		Answer  struct{ Action, Execution, Assertion string }
	}
	if read.Decode(&summary) != nil || read.Decode(&decision) != nil || json.Unmarshal(decision.Input, &input) != nil ||
		json.Unmarshal([]byte(input.Body), &body) != nil || input.Action != "assess" || input.Reason != "" ||
		body.Request != "apply" ||
		body.Answer.Action != "MISSING" || body.Answer.Execution != "MISSING" || body.Answer.Assertion != "MISSING" {
		t.Fatalf("missing proof was not reported against the request: %s", decision.Input)
	}
	entry.RelatedKeys = []string{"obs", "manifest"}
	if err := answerAssessment(t.Context(), peer, entry); err == nil || calls.Len() != 0 {
		t.Fatal("started work on an uncited expectation")
	}
}

func assessOrdinary(ctx context.Context, t *turn) error {
	if t.Caller != sessionID {
		return errors.New("unexpected Director")
	}
	var assessed []string
	for {
		page, err := outstandingAssessments(ctx, t)
		if err != nil {
			return err
		}
		entries := page.GetContext().GetEntries()
		if len(entries) == 0 {
			if page.GetContext().GetAvailability() != v1.ProofRecord_OUTCOME_SUCCEEDED {
				return errors.New("fulfillment collection settled with proof outstanding")
			}
			break
		}
		for _, e := range entries {
			if err := answerAssessment(ctx, t, e); err != nil {
				return err
			}
			assessed = append(assessed, e.GetConsumer().GetObligation())
		}
	}
	slices.Sort(assessed)
	if want := ordinaryObligations(); !slices.Equal(assessed, want) {
		return fmt.Errorf("the Director assessed obligations %v, want %v", assessed, want)
	}
	return nil
}
